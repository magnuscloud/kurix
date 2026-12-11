package onboard

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func staticCreds() aws.CredentialsProvider {
	return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "AKIATEST", SecretAccessKey: "secret", SessionToken: "tok"}, nil
	})
}

func TestOnDemandHourly(t *testing.T) {
	var gotTarget, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTarget = r.Header.Get("X-Amz-Target")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if !strings.Contains(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
			t.Error("request is not signed")
		}
		_, _ = w.Write([]byte(`{"PriceList":["{\"terms\":{\"OnDemand\":{\"X\":{\"priceDimensions\":{\"Y\":{\"unit\":\"Hrs\",\"pricePerUnit\":{\"USD\":\"0.1920000000\"}}}}}}}"]}`))
	}))
	defer srv.Close()
	p := NewPriceAPI(staticCreds())
	p.pricingURL = srv.URL
	v, err := p.OnDemandHourly(context.Background(), "eu-west-1", "m5.xlarge")
	if err != nil || v != 0.192 {
		t.Fatalf("price = %v, %v", v, err)
	}
	if gotTarget != "AWSPriceListService.GetProducts" || !strings.Contains(gotBody, `"m5.xlarge"`) || !strings.Contains(gotBody, `"eu-west-1"`) || !strings.Contains(gotBody, "Linux") {
		t.Fatalf("request: %s %s", gotTarget, gotBody)
	}
}

func TestOnDemandMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"PriceList":[]}`)) }))
	defer srv.Close()
	p := NewPriceAPI(staticCreds())
	p.pricingURL = srv.URL
	if _, err := p.OnDemandHourly(context.Background(), "us-east-1", "nope.large"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestSpotHourlyAveragesZones(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "DescribeSpotPriceHistory") || !strings.Contains(string(b), "Linux%2FUNIX") {
			t.Errorf("body %s", b)
		}
		_, _ = w.Write([]byte(`<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
<item><availabilityZone>a</availabilityZone><spotPrice>0.06</spotPrice></item>
<item><availabilityZone>b</availabilityZone><spotPrice>0.08</spotPrice></item>
<item><availabilityZone>a</availabilityZone><spotPrice>0.01</spotPrice></item>
</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`))
	}))
	defer srv.Close()
	p := NewPriceAPI(staticCreds())
	p.ec2URL = srv.URL
	v, err := p.SpotHourly(context.Background(), "us-east-1", "m5.xlarge")
	if err != nil || v < 0.0699 || v > 0.0701 {
		t.Fatalf("spot = %v, %v", v, err)
	}
}

func TestAccessDeniedDetected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"__type":"com.amazon#AccessDeniedException","message":"not allowed"}`))
	}))
	defer srv.Close()
	p := NewPriceAPI(staticCreds())
	p.pricingURL = srv.URL
	_, err := p.OnDemandHourly(context.Background(), "us-east-1", "m5.large")
	if err == nil || !IsAccessDenied(err) {
		t.Fatalf("want access denied, got %v", err)
	}
}
