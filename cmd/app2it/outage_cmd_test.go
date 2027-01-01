package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// The commands send what the API reads.
func TestServiceCommands(t *testing.T) {
	var calls []string
	var last models.OutageRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		last = models.OutageRequest{}
		if body, _ := io.ReadAll(r.Body); len(body) > 0 {
			if err := json.Unmarshal(body, &last); err != nil {
				t.Errorf("%s: %v", r.URL.Path, err)
			}
		}
		_ = json.NewEncoder(w).Encode(models.Project{Slug: "shop"})
	}))
	defer srv.Close()
	t.Setenv("APP2IT_API_URL", srv.URL)
	t.Setenv("APP2IT_TOKEN", "t")
	run := func(args ...string) error {
		cmd := newRootCmd()
		cmd.SetArgs(append(args, "--project", "shop"))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		return cmd.Execute()
	}
	if err := run("maintenance", "on", "--reason", "New prices", "--back-at", "30m"); err != nil {
		t.Fatal(err)
	}
	if last.Reason != "New prices" || last.BackAt == nil || time.Until(*last.BackAt).Round(time.Minute) != 30*time.Minute {
		t.Fatalf("maintenance sent %+v", last)
	}
	if err := run("disable", "--reason", "Owner left"); err != nil || last.Reason != "Owner left" {
		t.Fatalf("disable sent %+v, %v", last, err)
	}
	for _, args := range [][]string{{"maintenance", "off"}, {"enable"}, {"maintenance"}} {
		if err := run(args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	const p = "/api/projects/shop"
	if want := []string{"POST " + p + "/maintenance", "POST " + p + "/disable", "DELETE " + p + "/maintenance", "POST " + p + "/enable", "GET " + p}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %q", calls)
	}
	// A reason is required, and nothing is sent without one.
	for _, args := range [][]string{{"disable"}, {"maintenance", "on"}, {"maintenance", "on", "--reason", "x", "--back-at", "soon"}} {
		if err := run(args...); err == nil {
			t.Errorf("%v worked", args)
		}
	}
	if len(calls) != 5 {
		t.Fatalf("a refused command called the API: %q", calls[5:])
	}
}

func TestInventoryNamesAppsOutOfService(t *testing.T) {
	out := &models.Outage{Reason: "x"}
	for want, a := range map[string]models.AppInventoryItem{
		"shop":                  {Slug: "shop"},
		"shop (in maintenance)": {Slug: "shop", Maintenance: out},
		"shop (disabled)":       {Slug: "shop", Maintenance: out, Disabled: out},
	} {
		if got := inventoryName(a); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestPrintService(t *testing.T) {
	back := time.Now().Add(time.Hour)
	for want, p := range map[string]*models.Project{
		"shop is in service.":            {Slug: "shop"},
		"shop is disabled: Owner left":   {Slug: "shop", Disabled: &models.Outage{Reason: "Owner left"}},
		"shop is in maintenance: Prices": {Slug: "shop", Maintenance: &models.Outage{Reason: "Prices"}},
		"expect it back at":              {Slug: "shop", Maintenance: &models.Outage{Reason: "Prices", BackAt: &back}},
	} {
		var out strings.Builder
		printService(&out, p)
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in %q", want, out.String())
		}
	}
}
