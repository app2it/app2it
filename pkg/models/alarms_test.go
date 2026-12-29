package models

import (
	"os"
	"strings"
	"testing"
)

// The alarms in infra/aws/security-alarms.tf match audit actions by name.
func TestSecurityAlarmsNameRealActions(t *testing.T) {
	src, err := os.ReadFile("../../infra/aws/security-alarms.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{AuditAppVulnerable, AuditUserCreate, AuditDeployChecksOverridden, AuditSignInRefused} {
		if !strings.Contains(string(src), `$.action = \"`+action+`\"`) {
			t.Errorf("no alarm for %s", action)
		}
	}
	if n := strings.Count(string(src), "$.action = "); n != 4 {
		t.Errorf("%d patterns, want 4: add new ones to this test", n)
	}
}
