package testutil

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"testing"
)

// RequirePgDump skips the test unless pg_dump is at least as new as
// PostgresImage. PG_DUMP_REQUIRED=1 (set in CI) fails it instead.
func RequirePgDump(t *testing.T) {
	t.Helper()
	out, _ := exec.Command("pg_dump", "--version").Output()
	m := regexp.MustCompile(`\) (\d+)`).FindSubmatch(out)
	if m != nil {
		if major, _ := strconv.Atoi(string(m[1])); major >= 18 {
			return
		}
	}
	msg := "pg_dump 18 or later is not installed"
	if os.Getenv("PG_DUMP_REQUIRED") == "1" {
		t.Fatal(msg)
	}
	t.Skip(msg)
}
