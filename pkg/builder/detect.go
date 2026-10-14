package builder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnsupported is returned when no supported project type is detected.
var ErrUnsupported = errors.New("unsupported project")

// Step is one build command, run in the source directory.
type Step struct {
	Name string   `json:"name"`
	Cmd  []string `json:"cmd"`
}

func (s Step) String() string { return strings.Join(s.Cmd, " ") }

// Plan describes how to build and start a project.
type Plan struct {
	Runtime string `json:"runtime"`
	Steps   []Step `json:"steps"`
	// Start is the command that starts the app; the app must listen on $PORT.
	Start []string `json:"start"`
	// Warnings are surfaced in the build log but do not fail the build.
	Warnings []string `json:"warnings,omitempty"`
}

type packageJSON struct {
	Main    string            `json:"main"`
	Scripts map[string]string `json:"scripts"`
}

// Detect inspects a source tree and returns its build plan. V1 supports
// Node.js projects built with npm.
func Detect(dir string) (*Plan, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: no package.json found (appit currently deploys Node.js apps)", ErrUnsupported)
	}
	if err != nil {
		return nil, err
	}
	var pkg packageJSON
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return nil, fmt.Errorf("parse package.json: %w", err)
	}

	hasNpmLock := exists(dir, "package-lock.json") || exists(dir, "npm-shrinkwrap.json")
	if !hasNpmLock {
		for _, lock := range []string{"yarn.lock", "pnpm-lock.yaml", "bun.lockb", "bun.lock"} {
			if exists(dir, lock) {
				return nil, fmt.Errorf("%w: found %s, but only npm is supported so far; commit a package-lock.json", ErrUnsupported, lock)
			}
		}
	}

	plan := &Plan{Runtime: "nodejs"}
	if hasNpmLock {
		plan.Steps = append(plan.Steps, Step{"install", []string{"npm", "ci"}})
	} else {
		plan.Steps = append(plan.Steps, Step{"install", []string{"npm", "install"}})
		plan.Warnings = append(plan.Warnings, "no package-lock.json: dependency versions are not pinned; commit a lockfile for reproducible builds")
	}
	if _, ok := pkg.Scripts["build"]; ok {
		plan.Steps = append(plan.Steps, Step{"build", []string{"npm", "run", "build"}})
	}
	plan.Steps = append(plan.Steps, Step{"prune", []string{"npm", "prune", "--omit=dev"}})

	switch {
	case pkg.Scripts["start"] != "":
		plan.Start = []string{"npm", "start"}
	case pkg.Main != "" && exists(dir, pkg.Main):
		plan.Start = []string{"node", pkg.Main}
	default:
		for _, entry := range []string{"server.js", "index.js", "app.js"} {
			if exists(dir, entry) {
				plan.Start = []string{"node", entry}
				break
			}
		}
	}
	if plan.Start == nil {
		return nil, fmt.Errorf("%w: no way to start the app; add a \"start\" script to package.json", ErrUnsupported)
	}

	if !mentionsPort(dir) {
		plan.Warnings = append(plan.Warnings, "no reference to process.env.PORT found; the app must listen on the port in $PORT (default 3000)")
	}
	return plan, nil
}

func exists(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && info.Mode().IsRegular()
}

// maxPortScanBytes bounds how much source mentionsPort reads.
const maxPortScanBytes = 32 << 20

// mentionsPort reports whether any JavaScript or TypeScript source outside
// node_modules reads process.env.PORT. Frameworks that read PORT internally
// will produce a false warning, which is why this only warns.
func mentionsPort(dir string) bool {
	found := false
	var scanned int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipAll
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(p) {
		case ".js", ".mjs", ".cjs", ".ts", ".mts", ".cts":
		default:
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if scanned += info.Size(); scanned > maxPortScanBytes {
			return filepath.SkipAll
		}
		b, err := os.ReadFile(p)
		if err == nil && (bytes.Contains(b, []byte("process.env.PORT")) || bytes.Contains(b, []byte(`process.env["PORT"]`))) {
			found = true
		}
		return nil
	})
	return found
}
