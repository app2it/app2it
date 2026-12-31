package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

// appRepo makes a Git repository with files, commits the ones not in loose,
// and works in it.
func appRepo(t *testing.T, files map[string]string, loose ...string) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, append([]string{"rm", "-q", "--cached", "--ignore-unmatch", "none"}, loose...),
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "app"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func goodApp() map[string]string {
	return map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`, "package-lock.json": "{}", "server.js": "x.listen(process.env.PORT)"}
}

func TestCheckReadsTheRepositoryAsAPushSendsIt(t *testing.T) {
	appRepo(t, goodApp())
	var out strings.Builder
	if err := runCheck(&out, "", "", true); err != nil || strings.Contains(out.String(), "warning") || !strings.Contains(out.String(), "Node.js app, entry server.js, runtime nodejs24.x") {
		t.Fatalf("%v\n%s", err, out.String())
	}

	appRepo(t, goodApp(), "package-lock.json")
	os.WriteFile("server.js", []byte("changed, process.env.PORT"), 0o644)
	out.Reset()
	if err := runCheck(&out, "", "", true); err != nil || !strings.Contains(out.String(), "package-lock.json isn't in Git") || !strings.Contains(out.String(), "some changes aren't committed") {
		t.Fatalf("%v\n%s", err, out.String())
	}

	// From a subfolder, it still reads the project's folder.
	files := map[string]string{"docs/x.md": ""}
	for name, text := range goodApp() {
		files["apps/web/"+name] = text
	}
	dir := appRepo(t, files)
	t.Chdir(filepath.Join(dir, "docs"))
	if err := runCheck(&out, "apps/web", "", true); err != nil {
		t.Fatal(err)
	}
	if err := runCheck(&out, "", "", true); err == nil || !strings.Contains(err.Error(), "1 problem to fix") {
		t.Fatalf("the top folder has no app: %v", err)
	}
	if err := runCheck(&out, "apps/nope", "", true); err == nil {
		t.Fatal("a missing folder passed")
	}
}

func TestCheckAsksTheProject(t *testing.T) {
	project := models.ProjectInfo{AppProtected: false}
	project.Slug, project.RootDir = "shop", "web"
	env := []models.EnvVarView{{Key: "B", Secret: true, For: "app"}, {Key: "C", For: "both"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/projects/shop":
			json.NewEncoder(w).Encode(project)
		case "/api/projects/shop/env":
			json.NewEncoder(w).Encode(env)
		default:
			http.Error(w, `{"error":"no such project"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("APP2IT_API_URL", srv.URL)
	t.Setenv("APP2IT_TOKEN", "t")
	files := map[string]string{"web/app2it.toml": "[build]\nsecrets = [\"A\", \"B\", \"C\"]\n"}
	for name, text := range goodApp() {
		files["web/"+name] = text
	}
	appRepo(t, files)
	var out strings.Builder
	err := runCheck(&out, "", "shop", false)
	if err == nil || !strings.Contains(err.Error(), "2 problems to fix") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"shop is public", "needs A, and it isn't set", "needs B, which is set for the running app only"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	// A server that refuses or is away doesn't fail the check of the files.
	out.Reset()
	if err := runCheck(&out, "web", "other", false); strings.Contains(out.String(), "is public") || err != nil || !strings.Contains(out.String(), "Only the files were checked") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	srv.Close()
	out.Reset()
	if err := runCheck(&out, "web", "shop", false); err != nil || !strings.Contains(out.String(), "app2it didn't answer") {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

func TestSkillInstallReplacesOnlyItself(t *testing.T) {
	base := t.TempDir()
	var out strings.Builder
	for range 2 {
		if err := installSkill(&out, base, false); err != nil {
			t.Fatal(err)
		}
	}
	codex := filepath.Join(base, ".agents/skills/app2it/SKILL.md")
	claude := filepath.Join(base, ".claude/skills/app2it/SKILL.md")
	for _, file := range []string{codex, claude} {
		if b, err := os.ReadFile(file); err != nil || string(b) != agentSkill {
			t.Fatalf("%s: %v", file, err)
		}
	}
	os.WriteFile(codex, []byte("mine"), 0o644)
	os.WriteFile(claude, []byte("---\n"+skillMark+"old"), 0o644)
	if err := installSkill(&out, base, false); err == nil {
		t.Fatal("replaced someone's file")
	}
	if b, _ := os.ReadFile(claude); !strings.HasSuffix(string(b), "old") {
		t.Fatal("a refused install changed a file")
	}
	if err := installSkill(&out, base, true); err != nil {
		t.Fatal(err)
	}
}

// The skill must only name commands that exist.
func TestSkillNamesRealCommands(t *testing.T) {
	if !strings.HasPrefix(agentSkill, "---\n"+skillMark+"description: ") {
		t.Fatal("the skill has no front matter")
	}
	root := newRootCmd()
	for _, part := range strings.Split(agentSkill, "`app2it ")[1:] {
		line, _, _ := strings.Cut(part, "`")
		args := strings.Fields(line)
		if len(args) == 0 {
			continue
		}
		if cmd, _, err := root.Find(args[:1]); err != nil || cmd == root {
			t.Errorf("the skill names app2it %s", line)
		}
	}
}
