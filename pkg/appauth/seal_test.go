package appauth

import (
	"strings"
	"testing"
	"time"
)

func TestValidNext(t *testing.T) {
	for _, ok := range []string{"/", "/cart", "/a/b?x=1&y=%2F", "/#frag"} {
		if !ValidNext(ok) {
			t.Errorf("ValidNext(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "cart", "//evil.example", "/\\evil.example", "https://evil.example/", "/a\nb", "/\x7f", "/" + strings.Repeat("a", 2048)} {
		if ValidNext(bad) {
			t.Errorf("ValidNext(%q) = true", bad)
		}
	}
}

func TestSealBindsHostAndAcceptsPreviousKey(t *testing.T) {
	keys := SealKeys{Current: strings.Repeat("a", 64)}
	value := Seal(keys, "lantern.example.test", "h.p.s")
	if jwt, ok := Unseal(keys, "lantern.example.test", value); !ok || jwt != "h.p.s" {
		t.Fatalf("unseal = %q, %v", jwt, ok)
	}
	if _, ok := Unseal(keys, "kite.example.test", value); ok {
		t.Fatal("a cookie sealed for one host opened on another")
	}
	if _, ok := Unseal(keys, "lantern.example.test", "h.p.x"+value[len("h.p.s"):]); ok {
		t.Fatal("an altered token kept its seal")
	}
	rotated := SealKeys{Current: strings.Repeat("b", 64), Previous: keys.Current}
	if _, ok := Unseal(rotated, "lantern.example.test", value); !ok {
		t.Fatal("the previous key no longer opens a cookie during rotation")
	}
	if _, ok := Unseal(SealKeys{Current: strings.Repeat("b", 64)}, "lantern.example.test", value); ok {
		t.Fatal("a retired key still opens a cookie")
	}
	for _, bad := range []string{"", "nodot", ".", "h.p.s."} {
		if _, ok := Unseal(keys, "lantern.example.test", bad); ok {
			t.Fatalf("Unseal(%q) succeeded", bad)
		}
	}
}

func TestEdgeAssertion(t *testing.T) {
	keys := SealKeys{Current: strings.Repeat("c", 64)}
	now := time.Unix(1_800_000_000, 0)
	value := EdgeAssertion(keys, "lantern.example.test", now)
	if !VerifyEdgeAssertion(keys, "lantern.example.test", value, now.Add(59*time.Second)) {
		t.Fatal("fresh assertion refused")
	}
	if VerifyEdgeAssertion(keys, "lantern.example.test", value, now.Add(61*time.Second)) {
		t.Fatal("stale assertion accepted")
	}
	if VerifyEdgeAssertion(keys, "kite.example.test", value, now) {
		t.Fatal("assertion accepted for another host")
	}
	if !VerifyEdgeAssertion(SealKeys{Current: strings.Repeat("d", 64), Previous: keys.Current}, "lantern.example.test", value, now) {
		t.Fatal("previous key refused during rotation")
	}
	for _, bad := range []string{"", "123", "abc.def", value + "x"} {
		if VerifyEdgeAssertion(keys, "lantern.example.test", bad, now) {
			t.Fatalf("VerifyEdgeAssertion(%q) = true", bad)
		}
	}
	if VerifyEdgeAssertion(SealKeys{}, "lantern.example.test", value, now) {
		t.Fatal("no keys must refuse everything")
	}
}
