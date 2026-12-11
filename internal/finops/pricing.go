package finops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Price is what one instance type costs per hour.
type Price struct {
	List    float64 // On-Demand list price per hour
	Spot    float64 // live Spot price per hour, 0 when unknown
	Source  string
	Guessed bool // derived from vCPU and memory, not from a price list
}

// PriceBook finds instance prices. Azure prices come from the public
// Azure Retail Prices API when reachable and are kept for a day; AWS
// prices come from a built-in table of us-east-1 On-Demand list prices with
// a regional factor. Anything unknown is estimated from vCPU and memory and
// marked as such.
type PriceBook struct {
	HTTP *http.Client
	// CachePath keeps live prices between runs ("" keeps nothing).
	CachePath string
	// Offline never calls the network (the demo, tests).
	Offline bool

	mu     sync.Mutex
	cache  map[string]cachedPrice
	loaded bool
}

type cachedPrice struct {
	List, Spot float64
	At         time.Time
}

const priceTTL = 24 * time.Hour

// DefaultPriceBook caches under $KURIX_HOME.
func DefaultPriceBook() *PriceBook {
	home := os.Getenv("KURIX_HOME")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(h, ".kurix")
		}
	}
	pb := &PriceBook{HTTP: &http.Client{Timeout: 8 * time.Second}}
	if home != "" {
		pb.CachePath = filepath.Join(home, "finops-prices.json")
	}
	return pb
}

// awsLarge is the us-east-1 Linux On-Demand price of the .large size.
var awsLarge = map[string]float64{
	"m4": 0.10, "m5": 0.096, "m5a": 0.086, "m5n": 0.119, "m6i": 0.096, "m6a": 0.0864, "m6g": 0.077, "m7i": 0.1008, "m7a": 0.1159, "m7g": 0.0816,
	"c4": 0.10, "c5": 0.085, "c5a": 0.077, "c6i": 0.085, "c6a": 0.0765, "c6g": 0.068, "c7i": 0.0893, "c7g": 0.0725,
	"r4": 0.133, "r5": 0.126, "r5a": 0.113, "r6i": 0.126, "r6a": 0.1134, "r6g": 0.1008, "r7i": 0.1323, "r7g": 0.1071,
	"t2": 0.0928, "t3": 0.0832, "t3a": 0.0752, "t4g": 0.0672,
}

// awsArm maps an x86 family to its Graviton counterpart.
var awsArm = map[string]string{
	"m5": "m6g", "m5a": "m6g", "m6i": "m6g", "m6a": "m6g", "m7i": "m7g", "m7a": "m7g",
	"c5": "c6g", "c5a": "c6g", "c6i": "c6g", "c6a": "c6g", "c7i": "c7g",
	"r5": "r6g", "r5a": "r6g", "r6i": "r6g", "r6a": "r6g", "r7i": "r7g",
	"t3": "t4g", "t3a": "t4g", "t2": "t4g",
}

// awsRegion is each region's price relative to us-east-1 (rounded; the
// real factor varies a little by family).
var awsRegion = map[string]float64{
	"us-east-1": 1, "us-east-2": 1, "us-west-2": 1, "us-west-1": 1.17, "ca-central-1": 1.07,
	"eu-west-1": 1.1, "eu-west-2": 1.14, "eu-west-3": 1.16, "eu-central-1": 1.14, "eu-north-1": 1.0,
	"ap-south-1": 1.05, "ap-southeast-1": 1.17, "ap-southeast-2": 1.17, "ap-northeast-1": 1.2, "ap-northeast-2": 1.15,
	"sa-east-1": 1.5,
}

// azure2 is the East US Linux pay-as-you-go price of the 2-vCPU size, keyed
// by series letter, suffix and version.
var azure2 = map[string]float64{
	"Ds_v3": 0.096, "Ds_v4": 0.096, "Ds_v5": 0.096, "Das_v4": 0.096, "Das_v5": 0.086, "Dds_v5": 0.113,
	"Es_v3": 0.126, "Es_v4": 0.126, "Es_v5": 0.126, "Fs_v2": 0.085,
}

var azureFixed = map[string]float64{
	"Standard_B1s": 0.0104, "Standard_B2s": 0.0416, "Standard_B2ms": 0.0832, "Standard_B4ms": 0.166, "Standard_B8ms": 0.333,
}

var (
	awsTypeRE   = regexp.MustCompile(`^([a-z]+[0-9]+[a-z]*)\.([0-9]*)([a-z]+)$`)
	azureTypeRE = regexp.MustCompile(`^Standard_([A-Z])(\d+)([a-z]*)_v(\d+)$`)
)

func sizeUnits(prefix, name string) float64 {
	n := 1.0
	if prefix != "" {
		if v, err := strconv.ParseFloat(prefix, 64); err == nil {
			n = v
		}
	}
	switch name {
	case "nano":
		return 0.0625
	case "micro":
		return 0.125
	case "small":
		return 0.25
	case "medium":
		return 0.5
	case "large":
		return 1
	case "xlarge":
		return 2 * n
	}
	return 0
}

// AWSFamily returns the family of an instance type ("m5" for "m5.xlarge").
func AWSFamily(t string) string {
	if m := awsTypeRE.FindStringSubmatch(t); m != nil {
		return m[1]
	}
	return ""
}

// ArmEquivalent is the Graviton instance type to compare with an x86 one.
func ArmEquivalent(t string) (string, bool) {
	m := awsTypeRE.FindStringSubmatch(t)
	if m == nil {
		return "", false
	}
	arm, ok := awsArm[m[1]]
	if !ok {
		return "", false
	}
	return arm + "." + m[2] + m[3], true
}

// listPrice looks up the built-in price. ok is false when the type is
// unknown.
func builtin(provider, region, typ string) (float64, string, bool) {
	switch provider {
	case "aws":
		m := awsTypeRE.FindStringSubmatch(typ)
		if m == nil {
			return 0, "", false
		}
		base, ok := awsLarge[m[1]]
		units := sizeUnits(m[2], m[3])
		if !ok || units == 0 {
			return 0, "", false
		}
		f, known := awsRegion[region]
		if !known {
			f = 1.15
		}
		src := "AWS On-Demand list price (built-in reference, us-east-1"
		if region != "" && region != "us-east-1" {
			if known {
				src += fmt.Sprintf(" × %.2f for %s", f, region)
			} else {
				src += fmt.Sprintf(" × 1.15 assumed for %s", region)
			}
		}
		return base * units * f, src + ")", true
	case "azure":
		if p, ok := azureFixed[typ]; ok {
			return p, "Azure pay-as-you-go list price (built-in reference, East US)", true
		}
		m := azureTypeRE.FindStringSubmatch(typ)
		if m == nil {
			return 0, "", false
		}
		base, ok := azure2[m[1]+m[3]+"_v"+m[4]]
		n, _ := strconv.Atoi(m[2])
		if !ok || n == 0 {
			return 0, "", false
		}
		return base * float64(n) / 2, "Azure pay-as-you-go list price (built-in reference, East US)", true
	}
	return 0, "", false
}

// Lookup returns the price of an instance type. vcpu and memGiB are used
// only to estimate a type that is in no table.
func (pb *PriceBook) Lookup(ctx context.Context, provider, region, typ string, vcpu, memGiB float64) Price {
	if provider == "azure" && !pb.Offline && typ != "" && region != "" {
		if p, ok := pb.azureLive(ctx, region, typ); ok {
			return p
		}
	}
	if p, src, ok := builtin(provider, region, typ); ok {
		return Price{List: p, Source: src}
	}
	// Estimate: $0.030 per vCPU-hour and $0.0045 per GiB-hour reproduces an
	// m5.large; it is a rough guide for anything else.
	est := 0.03*vcpu + 0.0045*memGiB
	return Price{List: est, Source: "estimated from vCPU and memory (no price known for " + dashIfEmpty(typ) + ")", Guessed: true}
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "this instance type"
	}
	return s
}

// ---- Azure Retail Prices API -----------------------------------------------

func (pb *PriceBook) load() {
	if pb.loaded {
		return
	}
	pb.loaded = true
	pb.cache = map[string]cachedPrice{}
	if pb.CachePath == "" {
		return
	}
	if b, err := os.ReadFile(pb.CachePath); err == nil {
		_ = json.Unmarshal(b, &pb.cache)
	}
}

func (pb *PriceBook) save() {
	if pb.CachePath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(pb.CachePath), 0o700); err != nil {
		return
	}
	if b, err := json.Marshal(pb.cache); err == nil {
		_ = os.WriteFile(pb.CachePath, b, 0o600)
	}
}

var azureSafe = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

func (pb *PriceBook) azureLive(ctx context.Context, region, typ string) (Price, bool) {
	if !azureSafe.MatchString(region) || !azureSafe.MatchString(typ) {
		return Price{}, false
	}
	key := "azure|" + region + "|" + typ
	pb.mu.Lock()
	pb.load()
	if c, ok := pb.cache[key]; ok && time.Since(c.At) < priceTTL {
		pb.mu.Unlock()
		return Price{List: c.List, Spot: c.Spot, Source: "Azure Retail Prices API (cached, " + c.At.Format("2 Jan 15:04") + ")"}, true
	}
	pb.mu.Unlock()
	hc := pb.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 8 * time.Second}
	}
	filter := fmt.Sprintf("serviceName eq 'Virtual Machines' and armRegionName eq '%s' and armSkuName eq '%s' and priceType eq 'Consumption'", region, typ)
	u := "https://prices.azure.com/api/retail/prices?currencyCode=USD&$filter=" + url.QueryEscape(filter)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Price{}, false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Price{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Price{}, false
	}
	var body struct {
		Items []struct {
			RetailPrice float64 `json:"retailPrice"`
			SkuName     string  `json:"skuName"`
			ProductName string  `json:"productName"`
			MeterName   string  `json:"meterName"`
		} `json:"items"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body) != nil {
		return Price{}, false
	}
	var list, spot float64
	for _, it := range body.Items {
		if it.RetailPrice <= 0 || strings.Contains(it.ProductName, "Windows") {
			continue
		}
		switch {
		case strings.Contains(it.SkuName, "Low Priority"):
		case strings.Contains(it.SkuName, "Spot"):
			spot = it.RetailPrice
		default:
			list = it.RetailPrice
		}
	}
	if list == 0 {
		return Price{}, false
	}
	pb.mu.Lock()
	pb.cache[key] = cachedPrice{List: list, Spot: spot, At: time.Now()}
	pb.save()
	pb.mu.Unlock()
	return Price{List: list, Spot: spot, Source: "Azure Retail Prices API (live)"}, true
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// ---- AWS Price List and Spot price history ------------------------------------

// AWSPriceSource reads live AWS prices (read-only). Kurix's onboarding
// package implements it with the person's existing AWS sign-in.
type AWSPriceSource interface {
	OnDemandHourly(ctx context.Context, region, instanceType string) (float64, error)
	SpotHourly(ctx context.Context, region, instanceType string) (float64, error)
}

// LiveAWS returns the live On-Demand price of an instance type, and its
// Spot price when wantSpot. Answers are kept for a day on disk, so a cluster
// costs one request per instance type per day, not one per page view.
func (pb *PriceBook) LiveAWS(ctx context.Context, src AWSPriceSource, region, typ string, wantSpot bool) (Price, error) {
	if !azureSafe.MatchString(strings.ReplaceAll(strings.ReplaceAll(region, "-", "_"), ".", "_")) || !azureSafe.MatchString(strings.ReplaceAll(typ, ".", "_")) {
		return Price{}, errors.New("unexpected region or instance type name")
	}
	get := func(key string, fetch func() (float64, error)) (float64, time.Time, error) {
		pb.mu.Lock()
		pb.load()
		if c, ok := pb.cache[key]; ok && time.Since(c.At) < priceTTL {
			pb.mu.Unlock()
			return c.List, c.At, nil
		}
		pb.mu.Unlock()
		v, err := fetch()
		if err != nil {
			return 0, time.Time{}, err
		}
		now := time.Now()
		pb.mu.Lock()
		pb.cache[key] = cachedPrice{List: v, At: now}
		pb.save()
		pb.mu.Unlock()
		return v, now, nil
	}
	list, at, err := get("aws|"+region+"|"+typ, func() (float64, error) { return src.OnDemandHourly(ctx, region, typ) })
	if err != nil {
		return Price{}, err
	}
	p := Price{List: list, Source: "AWS Price List API, On-Demand (live, " + at.Format("2 Jan 15:04") + ")"}
	if wantSpot {
		// A missing Spot quote is not an error: the estimate is used.
		if v, _, err := get("awsspot|"+region+"|"+typ, func() (float64, error) { return src.SpotHourly(ctx, region, typ) }); err == nil {
			p.Spot = v
		}
	}
	return p, nil
}
