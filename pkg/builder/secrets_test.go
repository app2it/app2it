package builder

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

var (
	testKey    = "-----BEGIN " + "PRIVATE KEY-----\nMIIabcdefghijklmnop\nshort\n-----END PRIVATE KEY-----"
	secretEnv  = []string{"NPM_TOKEN=tok-abcabcab", "LONGER=tok-abcabcab-and-more", "PIN=1234", "KEY=" + testKey, "MODE=production"}
	secretKeys = []string{"NPM_TOKEN", "LONGER", "PIN", "KEY"}
)

func TestSecretMask(t *testing.T) {
	const in = "a tok-abcabcab b tok-abcabcab-and-more c 1234 production tok-ab tok-atok-abcabcab\nMIIabcdefghijklmnop\nshort -----BEGIN KEY-----\n" +
		"tok-abcabcab-and-mor!"
	const want = "a [NPM_TOKEN] b [LONGER] c 1234 production tok-ab tok-a[NPM_TOKEN]\n[KEY]\nshort -----BEGIN KEY-----\n" +
		"[NPM_TOKEN]-and-mor!"
	// However the output is split, the result is the same.
	for size := 1; size <= len(in); size++ {
		var out bytes.Buffer
		m := newSecretMask(&out, secretEnv, secretKeys)
		for rest := in; rest != ""; {
			n := min(size, len(rest))
			if got, err := m.Write([]byte(rest[:n])); err != nil || got != n {
				t.Fatalf("write = %d, %v", got, err)
			}
			rest = rest[n:]
		}
		m.Flush()
		if out.String() != want {
			t.Fatalf("in pieces of %d:\n got %q\nwant %q", size, out.String(), want)
		}
	}
	var out bytes.Buffer
	m := newSecretMask(&out, secretEnv, secretKeys)
	_, _ = io.WriteString(m, "whole key: "+testKey+"\nends early: tok-abcabca")
	m.Flush()
	if got := out.String(); got != "whole key: [KEY]\nends early: [LONGER]" {
		t.Fatalf("got %q", got)
	}
}

func TestLocalExecutorHidesSecrets(t *testing.T) {
	var out bytes.Buffer
	step := Step{Name: "build", Cmd: []string{"sh", "-c", `printf tok-; sleep 0.2; echo abcabcab; echo "$NPM_TOKEN" >&2; test "$NPM_TOKEN" = tok-abcabcab && echo real; (sleep 30 &)`}}
	if err := (&LocalExecutor{}).Run(context.Background(), BuildSpec{Dir: t.TempDir(), Steps: []Step{step}, Env: secretEnv, Secrets: secretKeys}, &out); err != nil {
		t.Fatal(err)
	}
	// The step's own line shows its command, which holds no value.
	if s := out.String(); strings.Contains(s, "\ntok-abcabcab") || strings.Count(s, "[NPM_TOKEN]") < 2 || !strings.Contains(s, "real") {
		t.Fatalf("log:\n%s", s)
	}
}

func TestCheckRelease(t *testing.T) {
	names := []string{"NPM_TOKEN", "PIN"}
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	clean := t.TempDir()
	write(clean, ".npmrc", "//r.example/:_authToken=${NPM_TOKEN}")
	write(clean, "a.js", "1234 tok-abcabca")
	if err := checkRelease(clean, secretEnv, names); err != nil {
		t.Fatal(err)
	}
	// At every kind of position around the edge between two reads.
	const chunk = 256 << 10
	for _, at := range []int{0, 5, chunk - 6, chunk, chunk + 3, chunk + 11, 2*chunk + 1, 3 * chunk} {
		dir := t.TempDir()
		write(dir, "public/app.js", strings.Repeat("x", at)+"tok-abcabcab"+strings.Repeat("y", 100))
		err := checkRelease(dir, secretEnv, names)
		if !errors.Is(err, errSecretInRelease) || !strings.Contains(err.Error(), "public/app.js") || !strings.Contains(err.Error(), "NPM_TOKEN") {
			t.Fatalf("at %d: %v", at, err)
		}
		if strings.Contains(err.Error(), "tok-") {
			t.Fatalf("the error shows the value: %v", err)
		}
	}
	link := t.TempDir()
	if err := os.Symlink("/x/tok-abcabcab", filepath.Join(link, "l")); err != nil {
		t.Fatal(err)
	}
	if err := checkRelease(link, secretEnv, names); !errors.Is(err, errSecretInRelease) {
		t.Fatalf("symlink: %v", err)
	}
}

func setVars(t *testing.T, f *poolFixture, vars ...models.EnvVar) {
	t.Helper()
	for _, v := range vars {
		v.ID, v.ProjectID = "ev_"+v.Key, "prj_1"
		if err := f.st.SetEnvVar(context.Background(), &v); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVariablesGoWhereTheySay(t *testing.T) {
	f := newPool(t, nodeApp)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	setVars(t, f,
		models.EnvVar{Key: "NPM_TOKEN", Value: "tok-abcabcab", IsSecret: true, Target: models.EnvForBuild},
		models.EnvVar{Key: "STRIPE_KEY", Value: "sk-12345678", IsSecret: true, Target: models.EnvForApp},
		models.EnvVar{Key: "OLD_KEY", Value: "old-12345678", IsSecret: true}, // set before targets existed
		models.EnvVar{Key: "API_URL", Value: "https://x", Target: models.EnvForBoth})
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusReady {
		t.Fatalf("%s\n%s", d.Status, d.BuildLog)
	}
	b := f.exe.Builds()[0]
	if got := strings.Join(b.Env, " "); got != "API_URL=https://x NPM_TOKEN=tok-abcabcab OLD_KEY=old-12345678" {
		t.Errorf("build env = %s", got)
	}
	if got := strings.Join(b.Secrets, " "); got != "NPM_TOKEN OLD_KEY" {
		t.Errorf("hidden = %s", got)
	}
	env := rel.reqs[0].Env
	if _, leaked := env["NPM_TOKEN"]; leaked || env["STRIPE_KEY"] == "" || env["OLD_KEY"] == "" || env["API_URL"] == "" {
		t.Errorf("app env = %v", env)
	}
	if !strings.Contains(d.BuildLog, "secrets the build doesn't get: STRIPE_KEY.") {
		t.Errorf("log:\n%s", d.BuildLog)
	}
}

func TestBuildOnlySecretInTheReleaseStopsTheDeploy(t *testing.T) {
	for target, want := range map[string]models.DeploymentStatus{models.EnvForBuild: models.StatusFailed, models.EnvForBoth: models.StatusBuilt} {
		f := newPool(t, nodeApp)
		f.exe.after = func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "bundle.js"), []byte("const t='tok-abcabcab'"), 0o644)
		}
		setVars(t, f, models.EnvVar{Key: "NPM_TOKEN", Value: "tok-abcabcab", IsSecret: true, Target: target})
		f.start(t)
		f.queue(t, "dep_1", models.TriggerPush, time.Now())
		f.pool.Notify()
		d := f.waitFor(t, "dep_1")
		if d.Status != want || (want == models.StatusFailed) != strings.Contains(d.BuildLog, "bundle.js contains the value of NPM_TOKEN") || strings.Contains(d.BuildLog, "tok-") {
			t.Errorf("%s: %s\n%s", target, d.Status, d.BuildLog)
		}
	}
}

func TestRequiredSecretsStopTheBuildFirst(t *testing.T) {
	files := map[string]string{ManifestFile: "[build]\nsecrets = [\"NPM_TOKEN\"]\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	for target, want := range map[string]string{"": "--secret --for build NPM_TOKEN --project", models.EnvForApp: "--for both NPM_TOKEN --project", models.EnvForBuild: ""} {
		f := newPool(t, files)
		if target != "" {
			setVars(t, f, models.EnvVar{Key: "NPM_TOKEN", Value: "tok-abcabcab", IsSecret: true, Target: target})
		}
		f.start(t)
		f.queue(t, "dep_1", models.TriggerPush, time.Now())
		f.pool.Notify()
		d := f.waitFor(t, "dep_1")
		if want == "" {
			if d.Status != models.StatusBuilt {
				t.Errorf("%s: %s", d.Status, d.BuildLog)
			}
		} else if !strings.Contains(d.BuildLog, want) || len(f.exe.Builds()) != 0 {
			t.Errorf("%q: error %q, %d builds", target, d.BuildLog, len(f.exe.Builds()))
		}
	}
}
