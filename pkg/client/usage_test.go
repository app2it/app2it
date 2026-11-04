package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/appit-platform/appit/pkg/usage"
)

func TestUsagePricesRoundTrip(t *testing.T) {
	var seen []string
	var put usage.Prices
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodPut {
			_ = json.NewDecoder(r.Body).Decode(&put)
		}
		_ = json.NewEncoder(w).Encode(UsagePrices{Prices: usage.DefaultPrices, Custom: r.Method == http.MethodPut})
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	ctx := context.Background()
	if _, err := c.UsagePrices(ctx); err != nil {
		t.Fatal(err)
	}
	p := usage.DefaultPrices
	p.RequestsPerMillion = 1
	if out, err := c.SetUsagePrices(ctx, p); err != nil || !out.Custom || put.RequestsPerMillion != 1 {
		t.Fatalf("set = %+v %v put=%+v", out, err, put)
	}
	if out, err := c.ResetUsagePrices(ctx); err != nil || out.Custom {
		t.Fatalf("reset = %+v %v", out, err)
	}
	want := []string{"GET /api/admin/usage-prices", "PUT /api/admin/usage-prices", "DELETE /api/admin/usage-prices"}
	for i, w := range want {
		if i >= len(seen) || seen[i] != w {
			t.Fatalf("requests = %v", seen)
		}
	}
}
