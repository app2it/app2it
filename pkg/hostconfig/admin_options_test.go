package hostconfig

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Every key Terraform's control_plane_env output can produce must be accepted,
// or host-config refuses to run at all. This reads the real output definition,
// so a new Terraform key can't be forgotten here again.
func TestParseEnvAcceptsEveryTerraformOutputKey(t *testing.T) {
	src, err := os.ReadFile("../../infra/aws/outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(src), `output "control_plane_env"`)
	if start < 0 {
		t.Fatal("control_plane_env output not found")
	}
	block := string(src)[start:]
	if end := strings.Index(block, "\n}\n"); end > 0 {
		block = block[:end]
	}
	keys := regexp.MustCompile(`"([A-Z][A-Z0-9_]+)=`).FindAllStringSubmatch(block, -1)
	if len(keys) < 10 {
		t.Fatalf("found only %d keys in control_plane_env; did its format change?", len(keys))
	}
	for _, k := range keys {
		if _, err := ParseEnv(strings.NewReader(k[1] + "=value\n")); err != nil {
			t.Errorf("Terraform outputs %s, but host-config refuses it: %v", k[1], err)
		}
	}
}

func TestFunctionPrefixReachesTheControlPlane(t *testing.T) {
	tf := parse(t)
	tf["APP2IT_FUNCTION_PREFIX"] = "acme-"
	cfg, err := Build(tf, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg[ControlPlane]["APP2IT_FUNCTION_PREFIX"]; got != "acme-" {
		t.Fatalf("APP2IT_FUNCTION_PREFIX = %q", got)
	}
}

func TestPreviewRuntimesOption(t *testing.T) {
	const key = "APP2IT_PREVIEW_RUNTIMES"
	cfg, err := Build(parse(t), nil, opts)
	if err != nil || cfg[ControlPlane][key] != "" {
		t.Fatalf("first install = %q, %v", cfg[ControlPlane][key], err)
	}
	allow := opts
	allow.PreviewRuntimes = "allow"
	if cfg, err = Build(parse(t), cfg, allow); err != nil || cfg[ControlPlane][key] != "allow" {
		t.Fatalf("allow = %q, %v", cfg[ControlPlane][key], err)
	}
	if cfg, err = Build(parse(t), cfg, opts); err != nil || cfg[ControlPlane][key] != "allow" {
		t.Fatalf("omitted = %q, %v", cfg[ControlPlane][key], err)
	}
	allow.PreviewRuntimes = "on"
	if _, err := Build(parse(t), nil, allow); err == nil {
		t.Fatal("accepted an unknown value")
	}
}

func TestDeployCheckModeOptions(t *testing.T) {
	set := opts
	set.CheckSecrets, set.CheckOwner = "off", "report"
	cfg, err := Build(parse(t), nil, set)
	if err != nil {
		t.Fatal(err)
	}
	cp := cfg[ControlPlane]
	if cp["APP2IT_CHECK_SECRETS"] != "off" || cp["APP2IT_CHECK_OWNER"] != "report" || cp["APP2IT_CHECK_SIGNIN"] != "report" {
		t.Fatalf("checks = %v %v %v", cp["APP2IT_CHECK_SECRETS"], cp["APP2IT_CHECK_OWNER"], cp["APP2IT_CHECK_SIGNIN"])
	}

	// An option overrides what an existing installation has, and an omitted one keeps it.
	again := opts
	again.CheckOwner = "block"
	cfg2, err := Build(parse(t), cfg, again)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2[ControlPlane]["APP2IT_CHECK_OWNER"] != "block" || cfg2[ControlPlane]["APP2IT_CHECK_SECRETS"] != "off" {
		t.Fatalf("rerun = owner %v, secrets %v", cfg2[ControlPlane]["APP2IT_CHECK_OWNER"], cfg2[ControlPlane]["APP2IT_CHECK_SECRETS"])
	}

	// Blocking on sign-in needs single sign-on, set now or already.
	noSSO := opts
	noSSO.CheckSignIn = "block"
	if _, err := Build(parse(t), nil, noSSO); err == nil || !strings.Contains(err.Error(), "single sign-on") {
		t.Fatalf("sign-in block without SSO: %v", err)
	}
	withSSO := noSSO
	withSSO.OIDCIssuerURL, withSSO.OIDCClientID, withSSO.OIDCClientSecret = "https://example.okta.com", "app2it", "client-secret"
	ssoCfg, err := Build(parse(t), nil, withSSO)
	if err != nil {
		t.Fatal(err)
	}
	if ssoCfg[ControlPlane]["APP2IT_CHECK_SIGNIN"] != "block" {
		t.Fatalf("sign-in with SSO = %q", ssoCfg[ControlPlane]["APP2IT_CHECK_SIGNIN"])
	}
	later := opts
	later.CheckSignIn = "block"
	if cfg3, err := Build(parse(t), ssoCfg, later); err != nil || cfg3[ControlPlane]["APP2IT_CHECK_SIGNIN"] != "block" {
		t.Fatalf("sign-in block with SSO already set: %v", err)
	}
	// Turning single sign-on off while sign-in blocks would stop the control plane at startup.
	off := opts
	off.DisableSSO = true
	if _, err := Build(parse(t), ssoCfg, off); err == nil || !strings.Contains(err.Error(), "single sign-on") {
		t.Fatalf("disabling SSO while sign-in blocks: %v", err)
	}

	for _, bad := range []string{"maybe", "BLOCK", " block"} {
		o := opts
		o.CheckSecrets = bad
		if _, err := Build(parse(t), nil, o); err == nil {
			t.Errorf("check mode %q accepted", bad)
		}
	}
}
