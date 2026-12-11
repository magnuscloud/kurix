package onboard

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// PriceAPI reads EC2 prices with the credentials Kurix already holds for a
// cluster's account. Both calls are read-only (pricing:GetProducts and
// ec2:DescribeSpotPriceHistory) and, like the other AWS calls here, are made
// directly instead of through the large SDK packages.
type PriceAPI struct {
	creds aws.CredentialsProvider
	hc    *http.Client
	// Test hooks: endpoint overrides.
	pricingURL, ec2URL string
}

// NewPriceAPI returns a price reader that signs with creds.
func NewPriceAPI(creds aws.CredentialsProvider) *PriceAPI {
	return &PriceAPI{creds: creds, hc: &http.Client{Timeout: 15 * time.Second}}
}

// PriceAPIForContext returns a price reader for a kubeconfig context Kurix
// configured (an SSO role or pasted STS keys). Contexts it did not create
// have no credentials Kurix can use: ErrNoCredentials.
func PriceAPIForContext(p Paths, contextName string) (*PriceAPI, error) {
	st, err := LoadState(p)
	if err != nil {
		return nil, err
	}
	c := st.ClusterByContext(contextName)
	if c == nil {
		return nil, ErrNoCredentials
	}
	creds, err := ClusterCredentials(p, *c)
	if err != nil {
		return nil, err
	}
	return NewPriceAPI(creds), nil
}

// ErrNoCredentials means Kurix has no AWS identity for this cluster.
var ErrNoCredentials = errors.New("Kurix has no AWS sign-in for this cluster (it was not added with Connect AWS)")

// IsAccessDenied reports whether err is AWS refusing the call, so the caller
// stops asking.
func IsAccessDenied(err error) bool {
	var e *apiError
	if errors.As(err, &e) {
		c := strings.ToLower(e.Code)
		return e.Status == http.StatusForbidden || e.Status == http.StatusUnauthorized ||
			strings.Contains(c, "accessdenied") || strings.Contains(c, "unauthorized") || strings.Contains(c, "expiredtoken") || strings.Contains(c, "unrecognizedclient")
	}
	return false
}

func (p *PriceAPI) rpc(service, region, u string) rpc {
	r := newRPC(accountConfig(region, p.creds), service)
	r.client = p.hc
	r.url = u
	return r
}

// OnDemandHourly is the Linux On-Demand price per hour of an instance type
// in a region, from the AWS Price List (the Pricing API lives in us-east-1).
func (p *PriceAPI) OnDemandHourly(ctx context.Context, region, instanceType string) (float64, error) {
	u := p.pricingURL
	if u == "" {
		u = "https://api.pricing.us-east-1.amazonaws.com/"
	}
	r := p.rpc("pricing", "us-east-1", u)
	filter := func(f, v string) map[string]string {
		return map[string]string{"Type": "TERM_MATCH", "Field": f, "Value": v}
	}
	body, _ := json.Marshal(map[string]any{
		"ServiceCode": "AmazonEC2",
		"Filters": []map[string]string{
			filter("instanceType", instanceType), filter("regionCode", region), filter("operatingSystem", "Linux"),
			filter("tenancy", "Shared"), filter("preInstalledSw", "NA"), filter("capacitystatus", "Used"),
		},
		"MaxResults": 10,
	})
	b, err := r.send(ctx, body, http.Header{
		"Content-Type": {"application/x-amz-json-1.1"},
		"X-Amz-Target": {"AWSPriceListService.GetProducts"},
	})
	if err != nil {
		return 0, err
	}
	var out struct {
		PriceList []string `json:"PriceList"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return 0, err
	}
	return parseOnDemand(out.PriceList)
}

// parseOnDemand picks the hourly USD price out of price list documents.
func parseOnDemand(list []string) (float64, error) {
	for _, doc := range list {
		var d struct {
			Terms struct {
				OnDemand map[string]struct {
					PriceDimensions map[string]struct {
						Unit         string            `json:"unit"`
						PricePerUnit map[string]string `json:"pricePerUnit"`
					} `json:"priceDimensions"`
				} `json:"OnDemand"`
			} `json:"terms"`
		}
		if json.Unmarshal([]byte(doc), &d) != nil {
			continue
		}
		for _, t := range d.Terms.OnDemand {
			for _, pd := range t.PriceDimensions {
				if pd.Unit != "Hrs" {
					continue
				}
				if v, err := strconv.ParseFloat(pd.PricePerUnit["USD"], 64); err == nil && v > 0 {
					return v, nil
				}
			}
		}
	}
	return 0, errors.New("the AWS Price List has no On-Demand price for this instance type and region")
}

// SpotHourly is the current Spot price per hour (Linux), averaged over the
// availability zones that quote one.
func (p *PriceAPI) SpotHourly(ctx context.Context, region, instanceType string) (float64, error) {
	u := p.ec2URL
	if u == "" {
		u = endpoint("ec2", region)
	}
	r := p.rpc("ec2", region, u)
	params := url.Values{}
	params.Set("Action", "DescribeSpotPriceHistory")
	params.Set("Version", ec2Version)
	params.Set("InstanceType.1", instanceType)
	params.Set("ProductDescription.1", "Linux/UNIX")
	params.Set("StartTime", time.Now().UTC().Format(time.RFC3339))
	b, err := r.send(ctx, []byte(params.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded; charset=utf-8"}})
	if err != nil {
		return 0, err
	}
	var out struct {
		Items []struct {
			Zone  string `xml:"availabilityZone"`
			Price string `xml:"spotPrice"`
		} `xml:"spotPriceHistorySet>item"`
	}
	if err := xml.Unmarshal(b, &out); err != nil {
		return 0, err
	}
	var sum float64
	var n int
	seen := map[string]bool{}
	for _, it := range out.Items {
		if seen[it.Zone] {
			continue
		}
		seen[it.Zone] = true
		if v, err := strconv.ParseFloat(it.Price, 64); err == nil && v > 0 {
			sum += v
			n++
		}
	}
	if n == 0 {
		return 0, fmt.Errorf("no Spot price quoted for %s in %s", instanceType, region)
	}
	return sum / float64(n), nil
}
