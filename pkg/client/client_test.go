package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
)

func TestDeploy(t *testing.T) {
	var gotPath string
	var gotReq models.DeployRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.Method + " " + r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotReq)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(models.Deployment{ID: "dep_1", CommitSHA: "abc", Trigger: models.TriggerManual})
	}))
	defer srv.Close()

	dep, err := (&Client{BaseURL: srv.URL}).Deploy(context.Background(), "demo", "main", false)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "POST /api/projects/demo/deployments" || gotReq.Ref != "main" {
		t.Errorf("request = %s %+v", gotPath, gotReq)
	}
	if dep.ID != "dep_1" {
		t.Errorf("deployment = %+v", dep)
	}
}

func TestDeployReturnsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"project \"ghost\" not found"}`))
	}))
	defer srv.Close()

	_, err := (&Client{BaseURL: srv.URL}).Deploy(context.Background(), "ghost", "", false)
	if err == nil || err.Error() != `project "ghost" not found` {
		t.Fatalf("err = %v, want API error message", err)
	}
}

func TestClientSendsBearerToken(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(models.User{Email: "ada@example.com"})
	}))
	defer srv.Close()

	u, err := (&Client{BaseURL: srv.URL, Token: "appit_secret"}).Me(context.Background())
	if err != nil || u.Email != "ada@example.com" {
		t.Fatalf("Me: %+v, %v", u, err)
	}
	if got != "Bearer appit_secret" {
		t.Fatalf("Authorization = %q", got)
	}
}

func TestHTTPErrorCarriesStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"this needs owner access"}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "t"}
	_, err := c.GetProject(context.Background(), "demo")
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusForbidden {
		t.Fatalf("err = %#v, want *HTTPError 403", err)
	}
	if err.Error() != "this needs owner access" {
		t.Fatalf("message = %q", err.Error())
	}
}
