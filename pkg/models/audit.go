package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// Audit actions.
const (
	AuditUserCreate      = "user.create"
	AuditUserDisable     = "user.disable"
	AuditUserEnable      = "user.enable"
	AuditUserDelete      = "user.delete"
	AuditUserErase       = "user.erase"
	AuditUserTokensReset = "user.tokens.reset"
	AuditUserSSOLink     = "user.sso.link"
	AuditProjectTransfer = "project.transfer"

	AuditProjectCreate    = "project.create"
	AuditProjectUpdate    = "project.update"
	AuditProjectDelete    = "project.delete"
	AuditProjectRemoved   = "project.removed" // cleanup after a deletion has finished
	AuditProjectExport    = "project.export"
	AuditDeployRequest    = "deploy.request"
	AuditDeployRollback   = "deploy.rollback"
	AuditPagePublish      = "page.publish"
	AuditDeployPromote    = "deploy.promote"
	AuditDeployTask       = "deploy.task" // a deploy task finished
	AuditPreviewLink      = "preview.link"
	AuditPreviewRemove    = "preview.remove"
	AuditGitHubConnect    = "github.connect"
	AuditGitHubDisconnect = "github.disconnect"
	AuditJobRun           = "job.run"
	AuditMaintenanceOn    = "project.maintenance.on"
	AuditMaintenanceOff   = "project.maintenance.off"
	AuditProjectDisable   = "project.disable"
	AuditProjectEnable    = "project.enable"
	AuditTaskRun          = "task.run"    // someone started a task
	AuditTaskCancel       = "task.cancel" // someone cancelled a run
	AuditTaskFinish       = "task.finish" // a task started by hand ended
	AuditGitPush          = "git.push"
	AuditEnvSet           = "env.set"
	AuditEnvUnset         = "env.unset"
	AuditDatabaseCreate   = "database.create"
	// A daily check found a serious problem in a live app, or no longer does.
	AuditAppVulnerable        = "app.vulnerable"
	AuditAppVulnerableCleared = "app.vulnerable.cleared"
	AuditDatabaseDelete       = "database.delete"
	AuditDatabaseExport       = "database.export"
	AuditDatabaseCredentials  = "database.credentials.read"
	AuditTokenCreate          = "token.create"
	AuditTokenRevoke          = "token.revoke"
	AuditQuotaDefaults        = "quota.defaults"
	AuditQuotaOrg             = "quota.org"
	AuditQuotaMember          = "quota.member"
	AuditUsagePrices          = "usage.prices"
	AuditUsagePricesReset     = "usage.prices.reset"
)

// AuditEvent records one action in the append-only audit log: who did what,
// to which resource, from where. The store assigns Seq (1, 2, 3, … with no
// gaps), Time, PrevHash and Hash. Each event's hash covers the previous
// event's hash, so any edit, removal or reordering breaks the chain
// (VerifyAuditChain).
//
// Events never hold a person's name or email address, because they can't be
// edited when someone asks to be erased. They name people by user ID, and
// AuditEntry adds the names when the log is shown.
type AuditEvent struct {
	Seq  int64     `json:"seq"`
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	// ActorID is a user ID, or what acted when it wasn't a user: "app2it",
	// "scim", "sso", "git-server" or "github:<login>".
	ActorID string `json:"actor_id"`
	// ActorEmail is only in events recorded before events named people by ID.
	// It stays so that their hashes still verify.
	ActorEmail string            `json:"actor_email,omitempty"`
	Source     string            `json:"source"` // client IP address
	Action     string            `json:"action"`
	TargetType string            `json:"target_type"` // "user" or "project"
	TargetID   string            `json:"target_id"`
	Detail     map[string]string `json:"detail,omitempty"`
	PrevHash   string            `json:"prev_hash"`
	Hash       string            `json:"hash"`
}

// AuditEntry is an audit event as app2it shows it, with the current email
// address of the people it names. Only the event itself is stored and hashed.
type AuditEntry struct {
	AuditEvent
	Actor string            `json:"actor"`
	Names map[string]string `json:"names,omitempty"` // user ID in the target or detail -> email
}

// ComputeHash returns the SHA-256 (hex) of the event's canonical JSON
// encoding without Hash. Time must already be UTC with microsecond
// precision, as stored.
func (e *AuditEvent) ComputeHash() string {
	canonical := *e
	canonical.Hash = ""
	canonical.Time = e.Time.UTC()
	// encoding/json writes struct fields in declaration order and map keys
	// sorted, so this encoding is stable.
	data, err := json.Marshal(canonical)
	if err != nil {
		panic(fmt.Sprintf("encode audit event: %v", err)) // only strings, ints and a time
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// VerifyAuditChain checks consecutive events (ascending Seq) that follow the
// event with sequence number afterSeq and hash prevHash ("" and 0 for the
// start of the log). It returns the last event's hash, to continue with the
// next page.
func VerifyAuditChain(events []*AuditEvent, afterSeq int64, prevHash string) (string, error) {
	for _, e := range events {
		if e.Seq != afterSeq+1 {
			return "", fmt.Errorf("audit event %d follows %d: events are missing or out of order", e.Seq, afterSeq)
		}
		if e.PrevHash != prevHash {
			return "", fmt.Errorf("audit event %d does not link to event %d", e.Seq, afterSeq)
		}
		if e.ComputeHash() != e.Hash {
			return "", fmt.Errorf("audit event %d was modified", e.Seq)
		}
		afterSeq, prevHash = e.Seq, e.Hash
	}
	return prevHash, nil
}

// SealAuditEvent sets e's chain fields after the event with sequence number
// prevSeq and hash prevHash. Stores call it while holding the log's lock.
func SealAuditEvent(e *AuditEvent, prevSeq int64, prevHash string, at time.Time) {
	e.Seq = prevSeq + 1
	e.Time = at.UTC().Truncate(time.Microsecond)
	e.PrevHash = prevHash
	e.Hash = e.ComputeHash()
}
