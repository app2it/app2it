package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestConfirmPublic(t *testing.T) {
	for _, c := range []struct {
		name        string
		yes, tty    bool
		input       string
		want        bool
		wantErr     string
		wantPrinted string
	}{
		{name: "yes flag", yes: true, want: true},
		{name: "not a terminal", wantErr: "--yes"},
		{name: "answered y", tty: true, input: "y\n", want: true, wantPrinted: "Make shop public?"},
		{name: "answered yes", tty: true, input: "YES\n", want: true},
		{name: "answered n", tty: true, input: "n\n", wantPrinted: "Cancelled."},
		{name: "empty answer", tty: true, input: "\n", wantPrinted: "Cancelled."},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			got, err := confirmPublic("shop", c.yes, c.tty, strings.NewReader(c.input), &out)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil || got != c.want || !strings.Contains(out.String(), c.wantPrinted) {
				t.Fatalf("got %v, %v, printed %q", got, err, out.String())
			}
		})
	}
}

func TestGrantRequest(t *testing.T) {
	if _, err := grantRequest("", "", ""); err == nil {
		t.Fatal("accepted neither --team nor --user")
	}
	if _, err := grantRequest("ops", "a@x.com", ""); err == nil {
		t.Fatal("accepted both --team and --user")
	}
	g, err := grantRequest("", "a@x.com", "admin")
	if err != nil || g.User != "a@x.com" || g.Role != "admin" || g.Team != "" {
		t.Fatalf("g = %+v, err %v", g, err)
	}
}
