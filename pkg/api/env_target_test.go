package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

func TestEnvTargets(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)
	set := func(body string, code int) string {
		t.Helper()
		rec := do(owner, http.MethodPost, "/api/projects/demo/env", body)
		if rec.Code != code {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	check := func(want string) {
		t.Helper()
		var got []string
		for _, v := range envList(t, owner) {
			got = append(got, v.Key+"="+v.For)
		}
		if s := strings.Join(got, " "); s != want {
			t.Fatalf("got %s, want %s", s, want)
		}
	}
	set(`[{"key":"A","value":"1"},{"key":"B","value":"secret-b","secret":true},{"key":"C","value":"secret-c","secret":true,"for":"build"}]`, 200)
	check("A=both B=app C=build")

	// A new value keeps the place.
	set(`[{"key":"C","value":"secret-c2","secret":true},{"key":"A","value":"2","secret":true}]`, 200)
	check("A=both B=app C=build")

	// Moving keeps the value and the secret flag.
	if body := set(`[{"key":"B","for":"both","keep_value":true}]`, 200); strings.Contains(body, "secret-b") {
		t.Fatal("the answer shows the value")
	}
	check("A=both B=both C=build")
	vars, _ := f.st.GetEnvVarsByProject(t.Context(), "prj_1")
	if b := vars[1]; b.Value != "secret-b" || !b.IsSecret || b.Target != models.EnvForBoth {
		t.Fatalf("moved = %+v", b)
	}

	if b := set(`[{"key":"A","value":"1","for":"prod"}]`, 400); !strings.Contains(b, "build, app or both") {
		t.Fatal(b)
	}
	if b := set(`[{"key":"NEW","for":"build","keep_value":true}]`, 400); !strings.Contains(b, "not set in demo") {
		t.Fatal(b)
	}
	set(`[{"key":"A","keep_value":true}]`, 400)
	set(`[{"key":"A","value":"x","for":"app","keep_value":true}]`, 400)
	check("A=both B=both C=build")
}
