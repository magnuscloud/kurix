package api

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/explore"
	"github.com/magnuscloud/kurix/internal/inspect"
)

func exploreDemo(t *testing.T) *httptest.Server {
	t.Helper()
	cs := demo.Clientset()
	in := demo.Wire(inspect.New(cs, demo.ContextName, "demo"), cs)
	ts := httptest.NewServer(NewServer(in, nil, nil).Handler())
	t.Cleanup(ts.Close)
	return ts
}

func getJSON(t *testing.T, url string, v any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if v != nil {
		_ = json.NewDecoder(res.Body).Decode(v)
	}
	return res.StatusCode
}

func TestExploreTypesIncludeCustomResources(t *testing.T) {
	ts := exploreDemo(t)
	var types []explore.ResourceType
	if c := getJSON(t, ts.URL+"/api/v1/explore/types", &types); c != 200 {
		t.Fatalf("status %d", c)
	}
	seen := map[string]bool{}
	for _, rt := range types {
		seen[rt.ID] = rt.Custom
	}
	if custom, ok := seen["certificates.cert-manager.io"]; !ok || !custom {
		t.Errorf("custom resource missing or not marked custom: %v", seen)
	}
	if custom, ok := seen["deployments.apps"]; !ok || custom {
		t.Errorf("deployments.apps missing or marked custom")
	}
}

func TestExploreListSearchAndAliases(t *testing.T) {
	ts := exploreDemo(t)
	var tab explore.Table
	// "po" is a short name for pods; q narrows by any cell.
	if c := getJSON(t, ts.URL+"/api/v1/explore/list?type=po&namespace=application-dev&q=payment", &tab); c != 200 {
		t.Fatalf("status %d", c)
	}
	if tab.Type.ID != "pods" || len(tab.Rows) == 0 {
		t.Fatalf("unexpected table: %+v", tab.Type)
	}
	for _, r := range tab.Rows {
		if !strings.Contains(r.Name, "payment") || r.Namespace != "application-dev" {
			t.Errorf("row %s/%s does not match the search", r.Namespace, r.Name)
		}
	}
	if tab.Scanned <= len(tab.Rows) {
		t.Errorf("scanned %d should exceed matched %d", tab.Scanned, len(tab.Rows))
	}
	// Paging: a limit of 1 leaves a continue token that yields the next row.
	var p1, p2 explore.Table
	getJSON(t, ts.URL+"/api/v1/explore/list?type=pods&limit=1", &p1)
	if p1.Continue == "" || len(p1.Rows) != 1 {
		t.Fatalf("expected one row and a continue token: %+v", p1)
	}
	getJSON(t, ts.URL+"/api/v1/explore/list?type=pods&limit=1&continue="+p1.Continue, &p2)
	if len(p2.Rows) != 1 || p2.Rows[0].Name == p1.Rows[0].Name {
		t.Errorf("second page repeats the first: %v / %v", p1.Rows, p2.Rows)
	}
	if c := getJSON(t, ts.URL+"/api/v1/explore/list?type=nonsense", nil); c != 404 {
		t.Errorf("unknown type: status %d, want 404", c)
	}
}

func TestExploreDescribeAndYAMLMaskSecrets(t *testing.T) {
	ts := exploreDemo(t)
	var sec explore.Table
	getJSON(t, ts.URL+"/api/v1/explore/list?type=secrets&namespace=application-dev", &sec)
	if len(sec.Rows) == 0 {
		t.Fatal("demo has no secrets")
	}
	name := sec.Rows[0].Name
	var y struct{ YAML string }
	if c := getJSON(t, ts.URL+"/api/v1/explore/yaml?type=secrets&namespace=application-dev&name="+name, &y); c != 200 {
		t.Fatalf("status %d", c)
	}
	if !strings.Contains(y.YAML, "<masked:") {
		t.Errorf("secret data not masked:\n%s", y.YAML)
	}
	if strings.Contains(y.YAML, "managedFields") {
		t.Errorf("managedFields should be hidden by default")
	}
	var d explore.Description
	getJSON(t, ts.URL+"/api/v1/explore/describe?type=secrets&namespace=application-dev&name="+name, &d)
	if !d.Masked || len(d.Sections) == 0 {
		t.Errorf("secret description should list masked keys: %+v", d)
	}

	// A pod's description has containers; a Deployment lists its pods.
	var dp explore.Description
	getJSON(t, ts.URL+"/api/v1/explore/describe?type=deploy&namespace=application-dev&name=orders-api", &dp)
	if len(dp.Related) == 0 || dp.Related[0].Kind != "Pod" {
		t.Errorf("deployment should list its pods: %+v", dp.Related)
	}
	var pd explore.Description
	getJSON(t, ts.URL+"/api/v1/explore/describe?type=pods&namespace=application-dev&name="+dp.Related[0].Name, &pd)
	if len(pd.Containers) == 0 {
		t.Errorf("pod description has no containers")
	}
	if c := getJSON(t, ts.URL+"/api/v1/explore/describe?type=pods&name=x", nil); c != 400 {
		t.Errorf("missing namespace: status %d, want 400", c)
	}
	if c := getJSON(t, ts.URL+"/api/v1/explore/yaml?type=pods&namespace=application-dev&name=nope", nil); c != 404 {
		t.Errorf("missing object: status %d, want 404", c)
	}
}

func TestExploreIsReadOnly(t *testing.T) {
	ts := exploreDemo(t)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req, _ := http.NewRequest(m, ts.URL+"/api/v1/explore/list?type=pods", nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s: status %d, want 405", m, res.StatusCode)
		}
	}
}

func TestLogsStream(t *testing.T) {
	ts := exploreDemo(t)
	var pods explore.Table
	getJSON(t, ts.URL+"/api/v1/explore/list?type=pods&namespace=application-dev&q=payment-service", &pods)
	pod := pods.Rows[0].Name

	// Previous run: finishes with an "end" event.
	res, err := http.Get(ts.URL + "/api/v1/logs?namespace=application-dev&pod=" + pod + "&previous=1&timestamps=1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body := readSSE(t, res.Body, "end", 5*time.Second)
	if !strings.Contains(body, "database unavailable") {
		t.Errorf("previous log missing: %s", body)
	}

	// Following keeps going until the client leaves.
	res2, err := http.Get(ts.URL + "/api/v1/logs?namespace=application-dev&pod=orders-api-7d9f8c3-akxpt&follow=1&tail=5")
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	sc := bufio.NewScanner(res2.Body)
	n := 0
	deadline := time.After(5 * time.Second)
	got := make(chan struct{})
	go func() {
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "event: lines") {
				n++
				if n >= 3 {
					close(got)
					return
				}
			}
		}
	}()
	select {
	case <-got:
	case <-deadline:
		t.Fatalf("follow produced %d batches, want a steady stream", n)
	}
	if c := getJSON(t, ts.URL+"/api/v1/logs?pod=x", nil); c != 400 {
		t.Errorf("missing namespace: status %d, want 400", c)
	}
}

func readSSE(t *testing.T, r interface{ Read([]byte) (int, error) }, until string, d time.Duration) string {
	t.Helper()
	var sb strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(readerFunc(r.Read))
		for sc.Scan() {
			sb.WriteString(sc.Text() + "\n")
			if sc.Text() == "event: "+until {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("no %q event in time; got:\n%s", until, sb.String())
	}
	return sb.String()
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
