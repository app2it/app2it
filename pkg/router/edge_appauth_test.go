package router

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/appauth"
)

func TestEdgeAppAuth(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	const host = "shop.example.test"
	keys := appauth.SealKeys{Current: strings.Repeat("a", 64)}
	previous := appauth.SealKeys{Current: strings.Repeat("b", 64)}
	now := time.Now()
	jwt := func(host, project string, exp time.Time, name string, iat ...time.Time) string {
		issued := now.Add(-time.Minute)
		if len(iat) > 0 {
			issued = iat[0]
		}
		head := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","kid":"k1","typ":"app2it-id+jwt"}`))
		// Exercise the full identity contract. Short toy payloads missed the
		// CloudFront instruction limit in the former byte-by-byte decoder.
		body, _ := json.Marshal(appauth.Claims{
			Issuer: "https://api.example.test", Audience: appauth.Audience(project),
			Host: host, Subject: "usr_267c0624fbfc9f05", Email: "builder@example.test",
			Name: name, Roles: []string{"admin"}, IssuedAt: issued.Unix(), Expiry: exp.Unix(),
			ID: "ati_0123456789abcdef", SessionID: "asi_0123456789abcdef", Version: 1,
		})
		return head + "." + base64.RawURLEncoding.EncodeToString(body) + ".c2lnbmF0dXJl"
	}
	valid := jwt(host, "prj_1", now.Add(10*time.Minute), "Zoë") // non-ASCII profile data
	sealed := appauth.Seal(keys, host, valid)
	env := map[string]string{
		"KEY": keys.Current, "PREV": previous.Current,
		"VALID_JWT": valid,
		"VALID":     sealed,
		"PAGE":      appauth.Seal(keys, "report.example.test", jwt("report.example.test", "prj_1", now.Add(10*time.Minute), "Zoë")),
		"OLDKEY":    appauth.Seal(previous, host, valid),
		"RENEW":     appauth.Seal(keys, host, jwt(host, "prj_1", now.Add(2*time.Minute), "Ada", now.Add(-13*time.Minute))),
		// Issued just now but capped near the session's end: never renewed.
		"CAPPED":        appauth.Seal(keys, host, jwt(host, "prj_1", now.Add(2*time.Minute), "Ada", now)),
		"EXPIRED":       appauth.Seal(keys, host, jwt(host, "prj_1", now.Add(-time.Minute), "Ada")),
		"OTHERHOST":     appauth.Seal(keys, "kite.example.test", jwt("kite.example.test", "prj_1", now.Add(10*time.Minute), "Ada")),
		"HOSTSWAP":      appauth.Seal(keys, host, jwt("kite.example.test", "prj_1", now.Add(10*time.Minute), "Ada")),
		"OTHERAPP":      appauth.Seal(keys, host, jwt(host, "prj_2", now.Add(10*time.Minute), "Ada")),
		"WRONGKEY":      appauth.Seal(appauth.SealKeys{Current: strings.Repeat("c", 64)}, host, valid),
		"TAMPERED":      jwt(host, "prj_1", now.Add(time.Hour), "Zoë") + sealed[strings.LastIndexByte(sealed, '.'):],
		"PROBE":         appauth.ProbeToken(keys, host, now.Add(appauth.ProbeTokenTTL)),
		"PROBE_OTHER":   appauth.ProbeToken(keys, "kite.example.test", now.Add(appauth.ProbeTokenTTL)),
		"PROBE_LONG":    appauth.ProbeToken(keys, host, now.Add(10*time.Minute)),
		"PROBE_EXPIRED": appauth.ProbeToken(keys, host, now.Add(-time.Second)),
	}
	// As published, without comments and indentation.
	published := filepath.Join(t.TempDir(), "edge.js")
	if err := os.WriteFile(published, []byte(renderEdge(t, "example.test")), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", "testdata/edge_appauth.js", published)
	cmd.Env = os.Environ()
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("edge app auth test: %v\n%s", err, out)
	}
	// The edge's assertions must verify with the Go side's checker.
	var assertions int
	for _, line := range strings.Split(string(out), "\n") {
		if value, ok := strings.CutPrefix(line, "EDGE "); ok {
			assertions++
			if !appauth.VerifyEdgeAssertion(keys, host, value, time.Now()) {
				t.Errorf("X-App2it-Edge %q does not verify", value)
			}
		}
	}
	if assertions != 3 || !strings.Contains(string(out), "edge app auth cases passed") {
		t.Fatalf("output:\n%s", out)
	}
}
