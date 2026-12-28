package builder

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

func TestChooseNode(t *testing.T) {
	for _, tc := range []struct {
		setting, engines, want string
		warns                  bool
	}{
		{"", "", "24", false},
		{"26", "24.x", "26", false},
		{"24", ">=26", "24", false},
		// Loose ranges that allow 24 stay on it.
		{"", ">=20", "24", false},
		{"", "*", "24", false},
		{"", ">= 18.0.0", "24", false},
		{"", "^24.15.0 || >=26.0.0", "24", false},
		{"", "20 - 26", "24", false},
		{"", "24.99.0", "24", false},
		{"", "<=24", "24", false},
		// Ranges that rule 24 out.
		{"", "26", "26", false},
		{"", "v26", "26", false},
		{"", "26.x", "26", false},
		{"", "^26.1.0", "26", false},
		{"", "~26.1", "26", false},
		{"", "26.15.1", "26", false},
		{"", ">=25", "26", false},
		{"", ">24", "26", false},
		{"", ">24.x <27", "26", false},
		{"", "22.x || 26.x", "26", false},
		{"", "25 - 26", "26", false},
		// Versions app2it doesn't run keep deploying on the default.
		{"", "20.x", "24", true},
		{"", "<24", "24", true},
		{"", "^22.1.0", "24", true},
		{"", "~25", "24", true},
		{"", ">=27", "24", true},
		{"", "lts/*", "24", true},
		{"", ">=26.0.0-rc.1", "24", true},
	} {
		var m models.App2itManifest
		m.Run.Node = tc.setting
		got, warnings, err := chooseNode(&m, tc.engines)
		if err != nil || got != tc.want || (len(warnings) > 0) != tc.warns {
			t.Errorf("chooseNode(%q, %q) = %q, %q, %v; want %q, warns %v", tc.setting, tc.engines, got, warnings, err, tc.want, tc.warns)
		}
	}
	var m models.App2itManifest
	m.Run.Node = "22"
	if _, _, err := chooseNode(&m, ""); err == nil || !strings.Contains(err.Error(), `"24" or "26"`) {
		t.Errorf("unsupported [run] node: %v", err)
	}
}

func TestDetectNodeVersion(t *testing.T) {
	const server = "listen(process.env.PORT)"
	for name, tc := range map[string]struct {
		files          map[string]string
		runtime, steps string
	}{
		"default": {map[string]string{"package.json": `{}`, "pnpm-lock.yaml": "", "server.js": server},
			"nodejs24.x", "corepack pnpm install --frozen-lockfile|corepack pnpm prune --prod"},
		"engines": {map[string]string{"package.json": `{"engines":{"node":">=26"}}`, "pnpm-lock.yaml": "", "server.js": server},
			"nodejs26.x", "npx --yes --prefix /tmp corepack@0.37.0 pnpm install --frozen-lockfile|npx --yes --prefix /tmp corepack@0.37.0 pnpm prune --prod"},
		"legacy engines list": {map[string]string{"package.json": `{"engines":["node >= 0.6"]}`, "package-lock.json": "", "server.js": server},
			"nodejs24.x", "npm ci|npm prune --omit=dev"},
		"app2it.toml": {map[string]string{"package.json": `{}`, "package-lock.json": "", "server.js": server, "app2it.toml": "[run]\nnode = \"26\"\n"},
			"nodejs26.x", "npm ci|npm prune --omit=dev"},
		"static site": {map[string]string{"package.json": `{"engines":{"node":"26"}}`, "yarn.lock": "", "app2it.toml": "[static]\ndir = \"dist\"\n"},
			"nodejs26.x", "npx --yes --prefix /tmp corepack@0.37.0 yarn install --frozen-lockfile"},
		"plain static site": {map[string]string{"index.html": "hi"}, "nodejs24.x", ""},
	} {
		plan, err := Detect(writeFiles(t, tc.files))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := strings.Join(stepCmds(plan), "|"); plan.LambdaRuntime != tc.runtime || got != tc.steps {
			t.Errorf("%s: %s, %s", name, plan.LambdaRuntime, got)
		}
	}
}

func TestContainerImageFollowsRuntime(t *testing.T) {
	e := &ContainerExecutor{Image: "registry.example.com/node:24"}
	for runtime, want := range map[string]string{
		"":           "registry.example.com/node:24",
		"nodejs24.x": "registry.example.com/node:24",
		"nodejs26.x": "public.ecr.aws/lambda/nodejs:26",
	} {
		if got := e.image(runtime); got != want {
			t.Errorf("image(%q) = %q, want %q", runtime, got, want)
		}
	}
}

func TestCheckNodeStepRefusesAnotherVersion(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	step := CheckNodeStep("99")
	out, err := exec.Command(step.Cmd[0], step.Cmd[1:]...).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "has no Node 99") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}
