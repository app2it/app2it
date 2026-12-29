package main

import (
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

func TestAuditTarget(t *testing.T) {
	entry := func(kind, id string, names map[string]string) models.AuditEntry {
		return models.AuditEntry{AuditEvent: models.AuditEvent{TargetType: kind, TargetID: id}, Names: names}
	}
	for want, e := range map[string]models.AuditEntry{
		"user ada@example.com": entry("user", "usr_1", map[string]string{"usr_1": "ada@example.com"}),
		"erased user (usr_1)":  entry("user", "usr_1", map[string]string{"usr_1": models.ErasedEmail("usr_1")}),
		"project prj_1":        entry("project", "prj_1", nil),
	} {
		if got := targetOf(e); got != want {
			t.Errorf("target = %q, want %q", got, want)
		}
	}
}
