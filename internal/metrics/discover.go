package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// svcMeta is what the metadata-only service list carries.
type svcMeta struct {
	Metadata struct {
		Name      string            `json:"name"`
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
}

var notPrometheus = regexp.MustCompile(`alertmanager|operator|node-exporter|pushgateway|kube-state|grafana|adapter|blackbox|exporter|kubelet|coredns|kube-proxy|etcd|scheduler|controller-manager|apiserver|thanos|reloader|webhook|agent`)

// score ranks a service as the Prometheus server; 0 means it is not one.
func score(m svcMeta) int {
	n := strings.ToLower(m.Metadata.Name)
	if !strings.Contains(n, "prometheus") || notPrometheus.MatchString(n) {
		return 0
	}
	s := 1
	l := m.Metadata.Labels
	switch {
	case l["app.kubernetes.io/component"] == "server" && l["app.kubernetes.io/name"] == "prometheus":
		s += 4 // prometheus-community/prometheus
	case strings.HasPrefix(l["app"], "kube-prometheus-stack-prometheus") || l["self-monitor"] == "true":
		s += 4 // kube-prometheus-stack
	}
	switch {
	case n == "prometheus-server" || strings.HasSuffix(n, "-prometheus-server"), strings.HasSuffix(n, "-prometheus"), n == "prometheus":
		s += 3
	case n == "prometheus-operated":
		s++ // a headless service that always exists next to the operator's
	}
	switch m.Metadata.Namespace {
	case "monitoring", "prometheus", "observability", "metrics", "kube-prometheus-stack":
		s++
	}
	return s
}

type svcFull struct {
	Spec struct {
		Ports []struct {
			Name string `json:"name"`
			Port int    `json:"port"`
		} `json:"ports"`
	} `json:"spec"`
}

// Discover finds the cluster's Prometheus: the best-ranked candidates are
// probed with a trivial query and the first that answers wins.
func Discover(ctx context.Context, hc *http.Client, base *url.URL) (Target, error) {
	cands, err := candidates(ctx, hc, base)
	if err != nil {
		return Target{}, err
	}
	var last error
	for i, m := range cands {
		if i == 3 {
			break
		}
		t, err := targetFor(ctx, hc, base, m)
		if err != nil {
			last = err
			continue
		}
		q := &ProxyQuerier{HTTP: hc, Base: base, T: t}
		if err := q.Probe(ctx); err != nil {
			last = err
			continue
		}
		return t, nil
	}
	if len(cands) == 0 {
		return Target{}, fmt.Errorf("%w: no service named like prometheus", ErrNoPrometheus)
	}
	return Target{}, fmt.Errorf("%w: found %s but it did not answer (%v)", ErrNoPrometheus, cands[0].Metadata.Namespace+"/"+cands[0].Metadata.Name, last)
}

func candidates(ctx context.Context, hc *http.Client, base *url.URL) ([]svcMeta, error) {
	var all []svcMeta
	cont := ""
	for page := 0; page < 4; page++ {
		u := *base
		u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/services"
		q := url.Values{"limit": {"500"}}
		if cont != "" {
			q.Set("continue", cont)
		}
		u.RawQuery = q.Encode()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		// Metadata only: names and labels, a fraction of the full objects.
		req.Header.Set("Accept", "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1,application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("%w: this sign-in may not list services; set the Prometheus service by hand on the Clusters page", ErrNoPrometheus)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("listing services: %d", resp.StatusCode)
		}
		var list struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []svcMeta `json:"items"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, err
		}
		for _, it := range list.Items {
			if score(it) > 0 {
				all = append(all, it)
			}
		}
		if cont = list.Metadata.Continue; cont == "" {
			break
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return score(all[i]) > score(all[j]) })
	return all, nil
}

func targetFor(ctx context.Context, hc *http.Client, base *url.URL, m svcMeta) (Target, error) {
	u := *base
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/namespaces/" + url.PathEscape(m.Metadata.Namespace) + "/services/" + url.PathEscape(m.Metadata.Name)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return Target{}, err
	}
	defer resp.Body.Close()
	var s svcFull
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&s) != nil {
		return Target{}, fmt.Errorf("reading service %s", m.Metadata.Name)
	}
	t := Target{Namespace: m.Metadata.Namespace, Service: m.Metadata.Name}
	best := -1
	for _, p := range s.Spec.Ports {
		r := 0
		switch {
		case p.Port == 9090:
			r = 3
		case p.Name == "http-web" || p.Name == "web" || p.Name == "http":
			r = 2
		case !strings.Contains(p.Name, "reloader") && !strings.Contains(p.Name, "grpc"):
			r = 1
		}
		if r > best {
			best = r
			t.Port = fmt.Sprint(p.Port)
			if p.Name != "" {
				t.Port = p.Name
			}
			if strings.HasPrefix(p.Name, "https") {
				t.Scheme = "https"
			}
		}
	}
	if best < 0 {
		return Target{}, fmt.Errorf("service %s has no ports", m.Metadata.Name)
	}
	return t, nil
}
