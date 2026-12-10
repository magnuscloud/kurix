package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Querier runs a Prometheus range query. The real one goes through the
// Kubernetes API server's service proxy; tests and the demo supply their own.
type Querier interface {
	QueryRange(ctx context.Context, expr string, start, end time.Time, step time.Duration) ([]Result, error)
}

// Result is one series of a Prometheus matrix.
type Result struct {
	Labels map[string]string
	Points []Point
}

// Target is a Prometheus service.
type Target struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Port      string `json:"port"`             // a port number or name
	Scheme    string `json:"scheme,omitempty"` // http (default) or https
}

func (t Target) String() string { return t.Namespace + "/" + t.Service + ":" + t.Port }

// ParseTarget reads "namespace/service:port" (the port is optional and
// defaults to 9090; "https:" may prefix the service).
func ParseTarget(s string) (Target, error) {
	s = strings.TrimSpace(s)
	ns, rest, ok := strings.Cut(s, "/")
	if !ok || ns == "" || rest == "" {
		return Target{}, fmt.Errorf("use the form namespace/service:port, for example monitoring/prometheus-server:80")
	}
	t := Target{Namespace: ns, Port: "9090"}
	if strings.HasPrefix(rest, "https:") {
		t.Scheme, rest = "https", strings.TrimPrefix(rest, "https:")
	} else {
		rest = strings.TrimPrefix(rest, "http:")
	}
	svc, port, hasPort := strings.Cut(rest, ":")
	if hasPort && port != "" {
		t.Port = port
	}
	t.Service = svc
	if !nameRE.MatchString(t.Namespace) || !nameRE.MatchString(t.Service) || !nameRE.MatchString(t.Port) {
		return Target{}, fmt.Errorf("that does not look like a service name")
	}
	return t, nil
}

// proxyPath is the API server path that reaches the service.
func (t Target) proxyPath(api string) string {
	name := t.Service + ":" + t.Port
	if t.Scheme == "https" {
		name = "https:" + name
	}
	return "/api/v1/namespaces/" + url.PathEscape(t.Namespace) + "/services/" + url.PathEscape(name) + "/proxy" + api
}

// ProxyQuerier queries Prometheus through the API server. Every call is a GET.
type ProxyQuerier struct {
	HTTP *http.Client
	Base *url.URL // the API server
	T    Target
}

type promResp struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
			Value  [2]any            `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

func (p *ProxyQuerier) get(ctx context.Context, api string, q url.Values) (*promResp, error) {
	u := *p.Base
	u.Path = strings.TrimRight(u.Path, "/") + p.T.proxyPath(api)
	u.RawPath = ""
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	var out promResp
	jerr := json.Unmarshal(body, &out)
	if resp.StatusCode != http.StatusOK && !(jerr == nil && out.Error != "") {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("prometheus proxy answered %d: %s", resp.StatusCode, msg)
	}
	if jerr != nil {
		return nil, fmt.Errorf("prometheus answered something that is not JSON")
	}
	if out.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s: %s", out.ErrorType, out.Error)
	}
	return &out, nil
}

// QueryRange implements Querier.
func (p *ProxyQuerier) QueryRange(ctx context.Context, expr string, start, end time.Time, step time.Duration) ([]Result, error) {
	out, err := p.get(ctx, "/api/v1/query_range", url.Values{
		"query": {expr},
		"start": {strconv.FormatInt(start.Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {strconv.Itoa(int(step.Seconds()))},
	})
	if err != nil {
		return nil, err
	}
	res := make([]Result, 0, len(out.Data.Result))
	for _, r := range out.Data.Result {
		pts := make([]Point, 0, len(r.Values))
		for _, v := range r.Values {
			t, _ := v[0].(float64)
			s, _ := v[1].(string)
			f, err := strconv.ParseFloat(s, 64)
			if err != nil || f != f || f > 1e300 || f < -1e300 { // NaN and Inf cannot be drawn
				continue
			}
			pts = append(pts, Point{t, f})
		}
		res = append(res, Result{Labels: r.Metric, Points: pts})
	}
	return res, nil
}

// Probe checks the service answers a trivial query.
func (p *ProxyQuerier) Probe(ctx context.Context) error {
	_, err := p.get(ctx, "/api/v1/query", url.Values{"query": {"1"}})
	return err
}
