// Command refreshprices rewrites internal/finops/prices.json, the built-in
// price table Kurix falls back to, from the AWS Price List API and the public
// Azure Retail Prices API. Run it before a release:
//
//	go run ./cmd/refreshprices
//
// It only reads prices. AWS needs a sign-in that may call pricing:GetProducts
// (the AWS CLI's, or AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY /
// AWS_SESSION_TOKEN in the environment). An entry that cannot be refreshed
// keeps its old value and is reported.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/magnuscloud/kurix/internal/finops"
	"github.com/magnuscloud/kurix/internal/onboard"
)

func main() {
	file := flag.String("file", "internal/finops/prices.json", "the table to rewrite")
	skipAWS := flag.Bool("skip-aws", false, "leave the AWS prices alone")
	skipAzure := flag.Bool("skip-azure", false, "leave the Azure prices alone")
	dry := flag.Bool("dry-run", false, "print the changes, write nothing")
	flag.Parse()

	raw, err := os.ReadFile(*file)
	if err != nil {
		fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		fatal(err)
	}
	tbl, err := finops.ParseTable(raw)
	if err != nil {
		fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var changed, failed int

	if !*skipAWS {
		creds, err := awsCreds()
		if err != nil {
			warn("AWS prices not refreshed: %v", err)
			failed++
		} else {
			api := onboard.NewPriceAPI(creds)
			aws := doc["aws"].(map[string]any)
			large := aws["largeUSEast1"].(map[string]any)
			for _, fam := range sortedKeys(tbl.AWS.Large) {
				v, err := api.OnDemandHourly(ctx, "us-east-1", fam+".large")
				if err != nil {
					warn("%s.large: %v (kept %.4f)", fam, err, tbl.AWS.Large[fam])
					failed++
					continue
				}
				changed += note(fam+".large us-east-1", tbl.AWS.Large[fam], v)
				large[fam] = v
			}
			// Regional factors from one reference type.
			ref, err := api.OnDemandHourly(ctx, "us-east-1", "m5.large")
			factors := aws["regionFactor"].(map[string]any)
			if err != nil {
				warn("regional factors not refreshed: %v", err)
				failed++
			} else {
				for _, reg := range sortedKeys(tbl.AWS.Region) {
					if reg == "us-east-1" {
						continue
					}
					v, err := api.OnDemandHourly(ctx, reg, "m5.large")
					if err != nil {
						warn("m5.large in %s: %v (kept %.2f)", reg, err, tbl.AWS.Region[reg])
						failed++
						continue
					}
					f := round(v/ref, 3)
					changed += note("region factor "+reg, tbl.AWS.Region[reg], f)
					factors[reg] = f
				}
			}
		}
	}

	if !*skipAzure {
		az := doc["azure"].(map[string]any)
		two := az["twoVCPUEastUS"].(map[string]any)
		for _, k := range sortedKeys(tbl.Azure.Two) {
			sku := azureSKU(k)
			v, err := azurePrice(ctx, sku)
			if err != nil {
				warn("%s: %v (kept %.4f)", sku, err, tbl.Azure.Two[k])
				failed++
				continue
			}
			changed += note(sku+" eastus", tbl.Azure.Two[k], v)
			two[k] = v
		}
		fixed := az["fixedEastUS"].(map[string]any)
		for _, sku := range sortedKeys(tbl.Azure.Fixed) {
			v, err := azurePrice(ctx, sku)
			if err != nil {
				warn("%s: %v (kept %.4f)", sku, err, tbl.Azure.Fixed[sku])
				failed++
				continue
			}
			changed += note(sku+" eastus", tbl.Azure.Fixed[sku], v)
			fixed[sku] = v
		}
	}

	doc["updated"] = time.Now().UTC().Format("2006-01-02")
	delete(doc, "note")
	fmt.Printf("%d prices changed, %d could not be refreshed.\n", changed, failed)
	if *dry {
		return
	}
	out, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(*file, append(out, '\n'), 0o644); err != nil {
		fatal(err)
	}
	fmt.Println("Wrote", *file, "- review the diff, then commit.")
}

func note(what string, old, v float64) int {
	if old == v {
		return 0
	}
	fmt.Printf("  %-32s %.4f -> %.4f\n", what, old, v)
	return 1
}

func round(v float64, places int) float64 {
	p := 1.0
	for i := 0; i < places; i++ {
		p *= 10
	}
	return float64(int(v*p+0.5)) / p
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func warn(f string, a ...any) { fmt.Fprintf(os.Stderr, "warning: "+f+"\n", a...) }
func fatal(err error)         { fmt.Fprintln(os.Stderr, "error:", err); os.Exit(1) }

// awsCreds uses the environment, else the AWS CLI's current sign-in.
func awsCreds() (aws.CredentialsProvider, error) {
	if id := os.Getenv("AWS_ACCESS_KEY_ID"); id != "" && os.Getenv("AWS_SECRET_ACCESS_KEY") != "" {
		c := aws.Credentials{AccessKeyID: id, SecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"), SessionToken: os.Getenv("AWS_SESSION_TOKEN")}
		return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return c, nil }), nil
	}
	out, err := exec.Command("aws", "configure", "export-credentials", "--format", "process").Output()
	if err != nil {
		return nil, fmt.Errorf("no AWS credentials in the environment and the AWS CLI could not provide them (%v)", err)
	}
	var p struct{ AccessKeyId, SecretAccessKey, SessionToken string }
	if err := json.Unmarshal(out, &p); err != nil || p.AccessKeyId == "" {
		return nil, fmt.Errorf("could not read the AWS CLI's credentials")
	}
	c := aws.Credentials{AccessKeyID: p.AccessKeyId, SecretAccessKey: p.SecretAccessKey, SessionToken: p.SessionToken}
	return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return c, nil }), nil
}

// azureSKU turns a table key like "Das_v4" into "Standard_D2as_v4".
func azureSKU(key string) string {
	series := key[:1]
	rest := key[1:]
	i := strings.Index(rest, "_v")
	return "Standard_" + series + "2" + rest[:i] + rest[i:]
}

func azurePrice(ctx context.Context, sku string) (float64, error) {
	filter := fmt.Sprintf("serviceName eq 'Virtual Machines' and armRegionName eq 'eastus' and armSkuName eq '%s' and priceType eq 'Consumption'", sku)
	u := "https://prices.azure.com/api/retail/prices?currencyCode=USD&$filter=" + url.QueryEscape(filter)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var body struct {
		Items []struct {
			RetailPrice float64 `json:"retailPrice"`
			SkuName     string  `json:"skuName"`
			ProductName string  `json:"productName"`
		} `json:"items"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&body) != nil {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	for _, it := range body.Items {
		if it.RetailPrice > 0 && !strings.Contains(it.ProductName, "Windows") && !strings.Contains(it.SkuName, "Spot") && !strings.Contains(it.SkuName, "Low Priority") {
			return it.RetailPrice, nil
		}
	}
	return 0, fmt.Errorf("no price listed")
}
