package router

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// cloudFrontFunctionLimit is CloudFront's maximum function size, 10 KB; the
// quota can't be raised (docs/design/app2it-managed-authentication.md,
// "Route-store capacity").
const cloudFrontFunctionLimit = 10 * 1024

// domainPlaceholder is what Terraform replaces with the quoted app_domain
// (infra/aws/routing.tf, local.route_function_code).
const domainPlaceholder = "__APP2IT_DOMAIN__"

// maxAppDomain reads the app_domain length bound from infra/aws/variables.tf,
// so this test and the Terraform validation can't drift apart.
func maxAppDomain(t *testing.T) int {
	t.Helper()
	vars, err := os.ReadFile("../../infra/aws/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`length\(var\.app_domain\) <= (\d+)`).FindSubmatch(vars)
	if m == nil {
		t.Fatal("infra/aws/variables.tf no longer bounds the length of app_domain; the edge function size depends on it")
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// edgeNoise is what Terraform takes out of edge.js: comments on their own
// lines, blank lines and indentation.
var edgeNoise = regexp.MustCompile(`(?m)^\s*(?://.*\n\s*)*`)

// renderEdge is edge.js as Terraform publishes it.
func renderEdge(t *testing.T, domain string) string {
	t.Helper()
	source, err := os.ReadFile("edge.js")
	if err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(domain) // jsonencode(var.app_domain)
	return strings.ReplaceAll(edgeNoise.ReplaceAllString(string(source), ""), domainPlaceholder, string(quoted))
}

// Terraform must take out the same text as these tests.
func TestTerraformRendersTheEdgeFunctionAlike(t *testing.T) {
	routing, err := os.ReadFile("../../infra/aws/routing.tf")
	if err != nil {
		t.Fatal(err)
	}
	want := `"/` + strings.ReplaceAll(edgeNoise.String(), `\`, `\\`) + `/", "")`
	if !strings.Contains(string(routing), want) {
		t.Fatalf("infra/aws/routing.tf doesn't have %s", want)
	}
}

// TestEdgeFunctionFitsCloudFront renders edge.js as Terraform does, with the
// longest app_domain Terraform accepts, and checks it fits CloudFront's limit.
// Terraform's own precondition counts characters, so the file must be ASCII
// for characters and bytes to agree.
func TestEdgeFunctionFitsCloudFront(t *testing.T) {
	source, err := os.ReadFile("edge.js")
	if err != nil {
		t.Fatal(err)
	}
	for i, b := range source {
		if b > 0x7f {
			t.Fatalf("edge.js has a non-ASCII byte at offset %d; keep it ASCII so Terraform's length check counts bytes", i)
		}
	}
	if n := strings.Count(string(source), domainPlaceholder); n != 1 {
		t.Fatalf("edge.js has %d %s placeholders, want 1", n, domainPlaceholder)
	}
	code := renderEdge(t, strings.Repeat("a", maxAppDomain(t)))
	if len(code) > cloudFrontFunctionLimit {
		t.Fatalf("edge.js renders to %d bytes with the longest app_domain; CloudFront allows %d. Shrink pkg/router/edge.js", len(code), cloudFrontFunctionLimit)
	}
	t.Logf("edge.js: %d of %d bytes with the longest app_domain (%d bytes free)", len(code), cloudFrontFunctionLimit, cloudFrontFunctionLimit-len(code))
}
