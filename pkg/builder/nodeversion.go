package builder

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/app2it/app2it/pkg/models"
)

// Node versions an app can run on, by major version. DefaultNode is used
// unless the project asks for another one.
const DefaultNode = "24"

var nodeVersions = []string{DefaultNode, "26"}

// corepackPackage supplies pnpm and Yarn on Node versions whose image has no
// corepack of its own (Node dropped it after 24).
const corepackPackage = "corepack@0.37.0"

// corepack is the command prefix that runs corepack on a Node version. npm
// refuses to run in a project whose devEngines allow only pnpm or Yarn, so
// --prefix points it at a directory without a package.json; the command still
// runs in the project.
func corepack(node string) []string {
	if node == DefaultNode {
		return []string{"corepack"}
	}
	return []string{"npx", "--yes", "--prefix", "/tmp", corepackPackage}
}

// lambdaRuntime is the Web Functions runtime of a Node version.
func lambdaRuntime(node string) string { return "nodejs" + node + ".x" }

// AlternateNode is the Node version of a runtime other than the default one,
// or "" for the default. Build images provide the default on their PATH.
func AlternateNode(runtime string) string {
	for _, v := range nodeVersions {
		if v != DefaultNode && runtime == lambdaRuntime(v) {
			return v
		}
	}
	return ""
}

// CheckNodeStep fails a build whose machine doesn't run the wanted Node
// version, rather than building it with another one.
func CheckNodeStep(node string) Step {
	return Step{Name: "check Node " + node, Cmd: []string{"node", "-e", `const want = process.argv[1], got = process.versions.node;
if (got.split(".")[0] !== want) { console.error("This installation's build image has no Node " + want + " (found " + got + "). Ask your administrator to rebuild it, or use Node ` + DefaultNode + `."); process.exit(1); }`, node}}
}

// chooseNode picks a project's Node version: [run] node in app2it.toml, then
// engines.node in package.json. engines is often a loose minimum such as
// ">=20", so it moves a project off the default only when it rules the
// default out.
func chooseNode(m *models.App2itManifest, engines string) (node string, warnings []string, err error) {
	if want := m.Run.Node; want != "" {
		for _, v := range nodeVersions {
			if want == v {
				return v, nil, nil
			}
		}
		return "", nil, fmt.Errorf("[run] node = %q in %s: use \"%s\"", want, ManifestFile, strings.Join(nodeVersions, "\" or \""))
	}
	engines = strings.TrimSpace(engines)
	if engines == "" {
		return DefaultNode, nil, nil
	}
	ranges, ok := parseNodeRange(engines)
	if ok {
		for _, v := range nodeVersions {
			major, _ := strconv.Atoi(v)
			if ranges.allowsMajor(major) {
				return v, nil, nil
			}
		}
	}
	return DefaultNode, []string{fmt.Sprintf("engines.node %q in package.json doesn't match a Node version app2it runs (%s); using Node %s",
		engines, strings.Join(nodeVersions, ", "), DefaultNode)}, nil
}

// version is a Node release. span is the half-open interval [from, to).
type (
	version  [3]int
	span     struct{ from, to version }
	nodeSpan []span
)

var maxVersion = version{math.MaxInt}

func (a version) less(b version) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func (s nodeSpan) allowsMajor(major int) bool {
	for _, r := range s {
		from, to := r.from, r.to
		if low := (version{major}); from.less(low) {
			from = low
		}
		if high := (version{major + 1}); high.less(to) {
			to = high
		}
		if from.less(to) {
			return true
		}
	}
	return false
}

var (
	rangeOperator = regexp.MustCompile(`(>=|<=|>|<|=|\^|~)\s+`)
	rangeHyphen   = regexp.MustCompile(`^(\S+)\s+-\s+(\S+)$`)
	comparator    = regexp.MustCompile(`^(>=|<=|>|<|=|\^|~)?v?(\d{1,9}|[xX*])(?:\.(\d{1,9}|[xX*]))?(?:\.(\d{1,9}|[xX*]))?$`)
)

// parseNodeRange reads an npm version range: alternatives joined by "||", each
// a hyphen range or a list of comparators that must all hold. ok is false for
// anything else, including prerelease tags.
func parseNodeRange(s string) (out nodeSpan, ok bool) {
	for _, alternative := range strings.Split(s, "||") {
		alternative = strings.TrimSpace(alternative)
		if m := rangeHyphen.FindStringSubmatch(alternative); m != nil {
			alternative = ">=" + m[1] + " <=" + m[2]
		}
		all := span{to: maxVersion}
		for _, field := range strings.Fields(rangeOperator.ReplaceAllString(alternative, "$1")) {
			one, ok := parseComparator(field)
			if !ok {
				return nil, false
			}
			if all.from.less(one.from) {
				all.from = one.from
			}
			if one.to.less(all.to) {
				all.to = one.to
			}
		}
		out = append(out, all)
	}
	return out, true
}

func parseComparator(s string) (span, bool) {
	m := comparator.FindStringSubmatch(s)
	if m == nil {
		return span{}, false
	}
	var v version
	parts := 0 // how many numbers were given before a wildcard or the end
	for _, p := range m[2:] {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		v[parts] = n
		parts++
	}
	if parts == 0 { // "*"
		return span{to: maxVersion}, true
	}
	// next is the first version after everything v covers: 24 covers all of
	// 24.x, 24.1 all of 24.1.x.
	next := func(position int) version {
		n := v
		n[position]++
		for i := position + 1; i < len(n); i++ {
			n[i] = 0
		}
		return n
	}
	after := next(parts - 1)
	switch m[1] {
	case ">=":
		return span{v, maxVersion}, true
	case ">":
		return span{after, maxVersion}, true
	case "<":
		return span{version{}, v}, true
	case "<=":
		return span{version{}, after}, true
	case "^":
		return span{v, next(0)}, true
	case "~":
		return span{v, next(min(parts-1, 1))}, true
	}
	return span{v, after}, true
}
