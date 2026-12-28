package checks

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type fakeScanner struct {
	findings []models.CheckFinding
	err      error
}

func (f fakeScanner) Scan(context.Context, string) ([]models.CheckFinding, error) {
	return f.findings, f.err
}

type fakeStore struct {
	users     map[string]*models.User
	orgs      map[string]bool
	protected bool
	err       error
}

func (s fakeStore) GetUserByID(_ context.Context, id string) (*models.User, error) {
	if s.err != nil {
		return nil, s.err
	}
	if u, ok := s.users[id]; ok {
		return u, nil
	}
	return nil, store.ErrNotFound
}

func (s fakeStore) GetOrgByID(_ context.Context, id string) (*models.Organization, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.orgs[id] {
		return &models.Organization{ID: id}, nil
	}
	return nil, store.ErrNotFound
}

func (s fakeStore) GetAppAuthPolicy(context.Context, string) (*models.AppAuthPolicy, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &models.AppAuthPolicy{Protected: s.protected}, nil
}

var secret = []models.CheckFinding{{File: "src/config.js", Line: 12, Rule: "generic-api-key"}}

func goodStore() fakeStore {
	return fakeStore{users: map[string]*models.User{"u1": {ID: "u1"}}, protected: true}
}

func find(t *testing.T, o Outcome, check string) models.CheckResult {
	t.Helper()
	for _, r := range o.Results {
		if r.Check == check {
			return r
		}
	}
	t.Fatalf("no %s result in %+v", check, o.Results)
	return models.CheckResult{}
}

func TestParseModeDefaultsToReport(t *testing.T) {
	for in, want := range map[string]Mode{"": Report, "off": Off, "report": Report, "block": Block} {
		if got, err := ParseMode(in); err != nil || got != want {
			t.Errorf("ParseMode(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseMode("Block"); err == nil {
		t.Error("ParseMode accepted an unknown mode")
	}
}

func TestSecretsByMode(t *testing.T) {
	p := &models.Project{ID: "p", OwnerID: "u1"}
	d := &models.Deployment{}
	tests := []struct {
		name    string
		mode    Mode
		scanner Scanner
		want    string
		blocked bool
	}{
		{"clean block", Block, fakeScanner{}, models.CheckPassed, false},
		{"found block", Block, fakeScanner{findings: secret}, models.CheckBlocked, true},
		{"found report", Report, fakeScanner{findings: secret}, models.CheckFailed, false},
		{"scanner error block", Block, fakeScanner{err: errors.New("boom")}, models.CheckBlocked, true},
		{"scanner error report", Report, fakeScanner{err: errors.New("boom")}, models.CheckNotRun, false},
		{"no scanner block", Block, nil, models.CheckBlocked, true},
		{"no scanner report", Report, nil, models.CheckNotRun, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Checker{Policy: Policy{Secrets: tt.mode, SignIn: Off, Owner: Off}, Scanner: tt.scanner, Store: goodStore()}
			o := c.Run(context.Background(), p, d, t.TempDir(), nil)
			if got := find(t, o, models.CheckSecrets).Result; got != tt.want {
				t.Errorf("result = %s, want %s", got, tt.want)
			}
			if o.Blocked() != tt.blocked {
				t.Errorf("Blocked = %v", o.Blocked())
			}
		})
	}
}

func TestOffSkipsTheCheck(t *testing.T) {
	c := &Checker{Policy: Policy{Secrets: Off, SignIn: Off, Owner: Off}, Scanner: fakeScanner{findings: secret}}
	if o := c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", nil); len(o.Results) != 0 {
		t.Errorf("results = %+v", o.Results)
	}
}

func TestSecretFailureTellsYouWhatToDoWithoutTheValue(t *testing.T) {
	c := &Checker{Policy: Policy{Secrets: Block, SignIn: Off, Owner: Off}, Scanner: fakeScanner{findings: secret}}
	o := c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", nil)
	line := strings.Join(o.Lines(), "\n")
	for _, want := range []string{"src/config.js:12", "generic-api-key", "app2it env set --secret", "rotate"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q missing from %q", want, line)
		}
	}
}

func TestScannerErrorTextIsNotRepeated(t *testing.T) {
	c := &Checker{Policy: Policy{Secrets: Block, SignIn: Off, Owner: Off}, Scanner: fakeScanner{err: errors.New("AKIA-secret-in-stderr")}}
	o := c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", nil)
	if strings.Contains(strings.Join(o.Lines(), " "), "AKIA") {
		t.Errorf("scanner error leaked: %v", o.Lines())
	}
}

func TestSignIn(t *testing.T) {
	policy := Policy{Secrets: Off, SignIn: Block, Owner: Off}
	live := &models.Deployment{Target: models.TargetLive}
	tests := []struct {
		name    string
		project models.Project
		dep     *models.Deployment
		st      fakeStore
		want    string
	}{
		{"protected", models.Project{}, live, fakeStore{protected: true}, models.CheckPassed},
		{"unprotected", models.Project{}, live, fakeStore{}, models.CheckBlocked},
		{"exempted", models.Project{PublicAllowed: true}, live, fakeStore{}, models.CheckPassed},
		{"empty target is live", models.Project{}, &models.Deployment{}, fakeStore{}, models.CheckBlocked},
		{"store error", models.Project{}, live, fakeStore{err: errors.New("down")}, models.CheckBlocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Checker{Policy: policy, Store: tt.st}
			if got := find(t, c.Run(context.Background(), &tt.project, tt.dep, "", nil), models.CheckSignIn).Result; got != tt.want {
				t.Errorf("result = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestSignInSkipsPrivateTargets(t *testing.T) {
	c := &Checker{Policy: Policy{Secrets: Off, SignIn: Block, Owner: Off}, Store: fakeStore{}}
	for _, target := range []string{models.TargetNext, models.TargetPreview} {
		if o := c.Run(context.Background(), &models.Project{}, &models.Deployment{Target: target}, "", nil); len(o.Results) != 0 {
			t.Errorf("%s: %+v", target, o.Results)
		}
	}
}

func TestOwner(t *testing.T) {
	now := models.Project{}.CreatedAt
	tests := []struct {
		name    string
		project models.Project
		st      fakeStore
		want    string
	}{
		{"active user", models.Project{OwnerID: "u1"}, goodStore(), models.CheckPassed},
		{"organization", models.Project{OrgID: "o1"}, fakeStore{orgs: map[string]bool{"o1": true}}, models.CheckPassed},
		{"none", models.Project{}, fakeStore{}, models.CheckBlocked},
		{"missing user", models.Project{OwnerID: "gone"}, fakeStore{}, models.CheckBlocked},
		{"disabled user", models.Project{OwnerID: "u1"}, fakeStore{users: map[string]*models.User{"u1": {DisabledAt: &now}}}, models.CheckBlocked},
		{"deleted user", models.Project{OwnerID: "u1"}, fakeStore{users: map[string]*models.User{"u1": {DeletedAt: &now}}}, models.CheckBlocked},
		{"store error", models.Project{OwnerID: "u1"}, fakeStore{err: errors.New("down")}, models.CheckBlocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Checker{Policy: Policy{Secrets: Off, SignIn: Off, Owner: Block}, Store: tt.st}
			if got := find(t, c.Run(context.Background(), &tt.project, &models.Deployment{}, "", nil), models.CheckOwner).Result; got != tt.want {
				t.Errorf("result = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestAllChecksReportTogether(t *testing.T) {
	c := &Checker{Policy: Policy{Secrets: Block, SignIn: Block, Owner: Block}, Scanner: fakeScanner{findings: secret}, Store: fakeStore{}}
	o := c.Run(context.Background(), &models.Project{}, &models.Deployment{}, "", nil)
	if len(o.Results) != 3 {
		t.Fatalf("results = %+v", o.Results)
	}
	if got := o.Summary(); got != "deploy checks failed: secrets, sign-in, owner" {
		t.Errorf("summary = %q", got)
	}
}

func TestRunMetadataSkipsTheScan(t *testing.T) {
	c := &Checker{Policy: Policy{Secrets: Block, SignIn: Block, Owner: Off}, Scanner: fakeScanner{findings: secret}, Store: fakeStore{}}
	o := c.RunMetadata(context.Background(), &models.Project{}, &models.Deployment{})
	if len(o.Results) != 1 || o.Results[0].Check != models.CheckSignIn {
		t.Errorf("results = %+v", o.Results)
	}
}
