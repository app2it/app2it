package builder

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/app2it/app2it/pkg/models"
)

// Static sites and binaries: Web Functions run Node, so app2it
// adds its own entry file that serves the files or starts the binary.

// RuntimeEntry is the bundle file the runtime imports for static sites and
// binaries; runtimeConfig sits next to it.
const (
	RuntimeEntry  = ".app2it/server.mjs"
	runtimeConfig = ".app2it/runtime.json"
)

//go:embed runtime/static-server.mjs
var staticServer []byte

//go:embed runtime/binary-launcher.mjs
var binaryLauncher []byte

// runtimeKind is "nodejs", "python", "static" or "binary" from app2it.toml, or
// from the project's files.
func runtimeKind(dir string, m *models.App2itManifest) (string, error) {
	switch m.Run.Type {
	case "", "node", "nodejs":
	case "python":
		return "python", nil
	case "static":
		return "static", nil
	case "binary":
		return "binary", nil
	default:
		return "", fmt.Errorf("[run] type = %q in %s: use \"node\", \"python\", \"static\" or \"binary\"", m.Run.Type, ManifestFile)
	}
	switch {
	case m.Run.Binary != "":
		return "binary", nil
	case m.Static.Dir != "":
		return "static", nil
	case !exists(dir, "package.json") && exists(dir, "index.html"):
		return "static", nil
	case m.Run.Type == "" && isPython(dir):
		return "python", nil
	}
	return "nodejs", nil
}

// detectServed plans a static site or binary. A package.json still gets its
// dependencies installed and build script run (e.g. a Vite site); otherwise
// only [build] command runs.
func detectServed(dir string, m *models.App2itManifest, kind string) (*Plan, error) {
	if m.Run.Entry != "" {
		return nil, fmt.Errorf("[run] entry does not apply to %s projects; remove it from %s", kind, ManifestFile)
	}
	plan := &Plan{Runtime: kind, Entry: RuntimeEntry, Database: m.Database.Enabled, SPA: m.Static.SPA}
	var pkg packageJSON
	if exists(dir, "package.json") {
		raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &pkg); err != nil {
			return nil, fmt.Errorf("parse package.json: %w", err)
		}
	}
	node, warnings, err := chooseNode(m, pkg.Engines.Node)
	if err != nil {
		return nil, err
	}
	plan.LambdaRuntime, plan.Warnings = lambdaRuntime(node), warnings
	if exists(dir, "package.json") {
		pm, err := detectPackageManager(dir, pkg, node)
		if err != nil {
			return nil, err
		}
		plan.PackageManager = pm.name
		plan.Warnings = append(plan.Warnings, pm.warnings...)
		plan.Steps = append(plan.Steps, Step{Name: "install", Cmd: pm.install})
		if m.Build.Command == "" && pkg.Scripts["build"] != "" {
			plan.Steps = append(plan.Steps, Step{Name: "build", Cmd: pm.runBuild})
		}
	}
	if m.Build.Command != "" {
		plan.Steps = append(plan.Steps, Step{Name: "build", Cmd: []string{"sh", "-c", m.Build.Command}})
	}
	switch kind {
	case "static":
		if m.Run.Binary != "" {
			return nil, fmt.Errorf("[run] binary does not apply to static sites")
		}
		if plan.StaticDir, err = cleanRel(m.Static.Dir, "."); err != nil {
			return nil, fmt.Errorf("[static] dir: %w", err)
		}
	case "binary":
		if m.Run.Binary == "" {
			return nil, fmt.Errorf("[run] type = \"binary\" needs [run] binary, the executable's path, in %s", ManifestFile)
		}
		if plan.Binary, err = cleanRel(m.Run.Binary, ""); err != nil {
			return nil, fmt.Errorf("[run] binary: %w", err)
		}
		plan.Warnings = append(plan.Warnings, "the binary must be built for linux/arm64 and listen on 0.0.0.0:$PORT (3000)")
	}
	return plan, nil
}

// cleanRel validates a bundle-relative path; empty returns def.
func cleanRel(p, def string) (string, error) {
	if p == "" {
		return def, nil
	}
	clean, err := models.CleanRootDir(p)
	if err != nil || clean == "" {
		return "", errors.New("must be a relative path inside the project")
	}
	return clean, nil
}

// PrepareRuntime adds app2it's entry file for static sites and binaries after
// the build, checks what it serves, and makes the binary executable.
func PrepareRuntime(dir string, plan *Plan) error {
	if plan.Runtime != "static" && plan.Runtime != "binary" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	config := map[string]any{}
	server := staticServer
	switch plan.Runtime {
	case "static":
		info, err := root.Stat(filepath.FromSlash(plan.StaticDir))
		if err != nil || !info.IsDir() {
			return fmt.Errorf("[static] dir %q is not a directory after the build", plan.StaticDir)
		}
		if _, err := root.Stat(filepath.Join(filepath.FromSlash(plan.StaticDir), "index.html")); errors.Is(err, fs.ErrNotExist) {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s has no index.html; / will answer 404", plan.StaticDir))
		}
		config["dir"], config["spa"] = plan.StaticDir, plan.SPA
	case "binary":
		info, err := root.Lstat(filepath.FromSlash(plan.Binary))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("binary %q does not exist after the build (or is not a regular file)", plan.Binary)
		}
		if err := root.Chmod(filepath.FromSlash(plan.Binary), 0o755); err != nil {
			return fmt.Errorf("make %s executable: %w", plan.Binary, err)
		}
		config["binary"] = plan.Binary
		server = binaryLauncher
	}
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	if err := writeBuildFile(dir, runtimeConfig, data); err != nil {
		return err
	}
	return writeBuildFile(dir, RuntimeEntry, server)
}
