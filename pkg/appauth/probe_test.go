package appauth

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProbeToken(t *testing.T) {
	keys := SealKeys{Current: strings.Repeat("a", 64)}
	exp := time.Unix(1_800_000_000, 0)
	token := ProbeToken(keys, "shop.example.test", exp)
	if !regexp.MustCompile(`^1800000000\.[A-Za-z0-9_-]{43}$`).MatchString(token) {
		t.Fatalf("token = %q", token)
	}
	if want := strconv.FormatInt(exp.Unix(), 10) + "." + mac(keys.Current, "probe|shop.example.test|1800000000"); token != want {
		t.Fatalf("token = %q, want %q", token, want)
	}
	if ProbeToken(keys, "other.example.test", exp) == token {
		t.Fatal("token is not bound to the host")
	}
	if ProbeCookieName != "__Host-app2it-probe" || ProbeTokenTTL != time.Minute {
		t.Fatal("probe constants changed; edge.js depends on them")
	}
}
