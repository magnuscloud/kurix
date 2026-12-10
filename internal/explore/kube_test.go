package explore

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

func TestKubeBackendListReadsServerTable(t *testing.T) {
	var gotPath, gotQuery, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("explorer sent %s", r.Method)
		}
		gotPath, gotQuery, gotAccept = r.URL.Path, r.URL.RawQuery, r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"Table","metadata":{"continue":"tok","remainingItemCount":7},
		 "columnDefinitions":[{"name":"Name","type":"string"},{"name":"Ready","type":"string"},{"name":"Node","type":"string","priority":1}],
		 "rows":[{"cells":["web-0","True","n1"],"object":{"metadata":{"name":"web-0","namespace":"shop"}}}]}`))
	}))
	defer srv.Close()
	be, err := NewKubeBackend(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	rt := ResourceType{ID: "certificates.cert-manager.io", Group: "cert-manager.io", Version: "v1", Resource: "certificates", Namespaced: true}
	tab, err := be.List(context.Background(), rt, ListOptions{Namespace: "shop", Limit: 500, LabelSelector: "app=web"})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/apis/cert-manager.io/v1/namespaces/shop/certificates" {
		t.Errorf("path %s", gotPath)
	}
	if !strings.Contains(gotQuery, "limit=500") || !strings.Contains(gotQuery, "labelSelector=app%3Dweb") {
		t.Errorf("query %s", gotQuery)
	}
	if !strings.Contains(gotAccept, "as=Table") {
		t.Errorf("Accept %q does not ask for a Table", gotAccept)
	}
	if tab.Continue != "tok" || tab.Remaining == nil || *tab.Remaining != 7 {
		t.Errorf("paging info lost: %+v", tab)
	}
	if len(tab.Columns) != 3 || tab.Columns[2].Priority != 1 || tab.Rows[0].Namespace != "shop" || tab.Rows[0].Cells[1] != "True" {
		t.Errorf("table not decoded: %+v", tab)
	}
}

func TestKubeBackendMapsAPIErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"kind":"Status","code":403,"message":"secrets is forbidden: User \"x\" cannot list resource"}`))
	}))
	defer srv.Close()
	be, _ := NewKubeBackend(&rest.Config{Host: srv.URL})
	_, err := be.List(context.Background(), ResourceType{Version: "v1", Resource: "secrets"}, ListOptions{Limit: 10})
	ae, ok := err.(*APIError)
	if !ok || ae.Code != 403 || !strings.Contains(ae.Message, "forbidden") {
		t.Errorf("err = %#v", err)
	}
}
