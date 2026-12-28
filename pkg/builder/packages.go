package builder

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/app2it/app2it/pkg/checks"
)

// maxLockfile bounds what is read of a lockfile. Large ones are a few MB.
const maxLockfile = 64 << 20

// Packages reads what the app in dir installs, from the file its build will
// use. It parses the app's files as data and runs nothing. An error is one
// Detect also returns for this source.
func Packages(dir string) (*checks.Packages, error) {
	manifest, err := LoadManifest(dir)
	if err != nil {
		return nil, err
	}
	kind, err := runtimeKind(dir, manifest)
	if err != nil {
		return nil, err
	}
	if kind == "python" {
		return pythonPackages(dir)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return &checks.Packages{}, nil
	}
	if err != nil {
		return nil, err
	}
	var pkg packageJSON
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return nil, err
	}
	var needs struct {
		Dependencies map[string]any `json:"dependencies"`
		Dev          map[string]any `json:"devDependencies"`
		Optional     map[string]any `json:"optionalDependencies"`
	}
	_ = json.Unmarshal(raw, &needs) // odd shapes count as none declared
	declared := len(needs.Dependencies)+len(needs.Dev)+len(needs.Optional) > 0

	files, create := []string{"npm-shrinkwrap.json", "package-lock.json"}, "npm install" // npm prefers the shrinkwrap
	switch packageManagerName(dir, pkg) {
	case "pnpm":
		files, create = []string{"pnpm-lock.yaml"}, "pnpm install"
	case "yarn":
		files, create = []string{"yarn.lock"}, "yarn install"
	}
	for _, name := range files {
		if exists(dir, name) {
			format := name
			if name == "npm-shrinkwrap.json" {
				format = "package-lock.json"
			}
			return lockfile(dir, name, format, declared), nil
		}
	}
	if !declared {
		return &checks.Packages{}, nil
	}
	return noLockfile(files[len(files)-1], create), nil
}

func noLockfile(name, create string) *checks.Packages {
	return &checks.Packages{Missing: "there is no " + name + ", so the exact versions aren't known. Run " + create + ", commit " + name + " and push again to have them checked."}
}

func lockfile(dir, name, format string, declared bool) *checks.Packages {
	content, err := readRegular(filepath.Join(dir, name))
	return &checks.Packages{File: name, Format: format, Content: content, Declared: declared, Unreadable: err != nil}
}

// readRegular reads an ordinary file. The repository chooses these names, so
// a link must not lead to a file of the host's.
func readRegular(name string) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxLockfile {
		return nil, errors.New("not an ordinary file, or too large")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxLockfile))
}

func pythonPackages(dir string) (*checks.Packages, error) {
	var project pyproject
	if exists(dir, "pyproject.toml") {
		if _, err := toml.DecodeFile(filepath.Join(dir, "pyproject.toml"), &project); err != nil {
			return nil, err
		}
	}
	source, err := pythonSource(dir, project)
	if err != nil {
		return nil, err
	}
	switch source {
	case "uv.lock":
		return lockfile(dir, source, source, len(project.Project.Dependencies) > 0), nil
	case "requirements.txt":
		r := requirements{dir: dir, exact: map[string][]string{}, pins: map[string]string{}}
		if err := r.read(source, false, 0); err != nil {
			return &checks.Packages{File: source, Unreadable: true}, nil
		}
		return r.packages(source), nil
	case "none":
		return &checks.Packages{}, nil
	}
	return noLockfile("uv.lock", "uv lock"), nil
}

// requirements collects the exact versions in a requirements.txt and the files
// it includes. The scanner would read "flask>=1.0" as version 1.0, a false
// alarm, so it gets only what is pinned.
type requirements struct {
	dir   string
	names []string
	exact map[string][]string // from requirements; markers can give one package several
	pins  map[string]string   // from constraints, for packages that are required
	files int
}

var (
	requirementLine = regexp.MustCompile(`^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)\s*(?:\[[^\]]*\])?\s*(.*)$`)
	exactVersion    = regexp.MustCompile(`^\(?\s*={2,3}\s*([A-Za-z0-9.!+_-]+)\s*\)?$`)
	requirementOpt  = regexp.MustCompile(`^(-r|--requirement|-c|--constraint)(?:\s*=\s*|\s+|)(\S+)`)
	nameSeparators  = regexp.MustCompile(`[-_.]+`)
)

func (r *requirements) read(name string, constraint bool, depth int) error {
	if r.files++; r.files > 50 || depth > 10 {
		return errors.New("too many included files")
	}
	// Includes are followed inside the app only.
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return errors.New("an included file is outside the app")
	}
	raw, err := readRegular(filepath.Join(r.dir, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\\\n", " ")
	for line := range strings.Lines(text) {
		if i := strings.Index(" "+line, " #"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if m := requirementOpt.FindStringSubmatch(line); m != nil {
			if err := r.read(path.Join(path.Dir(name), m[2]), constraint || strings.HasPrefix(m[1], "-c") || m[1] == "--constraint", depth+1); err != nil {
				return err
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "-") {
			continue // blank, or an option such as --index-url
		}
		spec, _, _ := strings.Cut(line, ";") // an environment marker
		spec, _, _ = strings.Cut(spec, " --")
		m := requirementLine.FindStringSubmatch(strings.TrimSpace(spec))
		if m == nil {
			m = []string{"", "", ""}
		}
		pkg, version := strings.ToLower(nameSeparators.ReplaceAllString(m[1], "-")), ""
		if pkg == "" || strings.Contains(m[2], "://") && !strings.HasPrefix(m[2], "@") {
			pkg = "a URL or path" // not shown: a URL can hold a password
		}
		if v := exactVersion.FindStringSubmatch(strings.TrimSpace(m[2])); v != nil {
			version = v[1]
		}
		if constraint {
			if version != "" {
				r.pins[pkg] = version
			}
			continue
		}
		if !slices.Contains(r.names, pkg) {
			r.names = append(r.names, pkg)
		}
		if version != "" {
			r.exact[pkg] = append(r.exact[pkg], version)
		}
	}
	return nil
}

func (r *requirements) packages(file string) *checks.Packages {
	p := &checks.Packages{File: file, Format: "requirements.txt", Declared: true}
	var pinned strings.Builder
	for _, name := range r.names {
		versions := r.exact[name]
		if len(versions) == 0 && r.pins[name] != "" {
			versions = []string{r.pins[name]}
		}
		if len(versions) == 0 {
			p.Unpinned = append(p.Unpinned, name)
		}
		for _, version := range versions {
			pinned.WriteString(name + "==" + version + "\n")
		}
	}
	if len(r.names) == 0 {
		return &checks.Packages{}
	}
	p.Content = []byte(pinned.String())
	return p
}
