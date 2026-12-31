package builder

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/app2it/app2it/pkg/models"
)

// secretLine is the shortest line of a many-line secret, such as a private
// key, that is also looked for by itself.
const secretLine = 16

type secretPattern struct {
	name  string
	value []byte
}

// secretPatterns are the texts that give away the named variables in env,
// longest first. Values too short to tell from ordinary text are left out.
func secretPatterns(env, names []string) []secretPattern {
	secret := make(map[string]bool, len(names))
	for _, n := range names {
		secret[n] = true
	}
	var out []secretPattern
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if !secret[name] || len(value) < models.MinHiddenSecret {
			continue
		}
		out = append(out, secretPattern{name, []byte(value)})
		if lines := strings.Split(value, "\n"); len(lines) > 1 {
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if len(line) >= secretLine && !strings.HasPrefix(line, "-----") {
					out = append(out, secretPattern{name, []byte(line)})
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].value) > len(out[j].value) })
	return out
}

// secretMask replaces secret values in what is written through it with
// [NAME]. It holds back text that could be the start of one, so a value split
// across writes is found too. Flush passes on what is held.
type secretMask struct {
	mu       sync.Mutex
	out      io.Writer
	patterns []secretPattern
	first    [256]bool // bytes that a pattern starts with
	held     []byte
}

func newSecretMask(out io.Writer, env, names []string) *secretMask {
	m := &secretMask{out: out, patterns: secretPatterns(env, names)}
	for _, p := range m.patterns {
		m.first[p.value[0]] = true
	}
	return m
}

func (m *secretMask) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.patterns) == 0 {
		return m.out.Write(p)
	}
	buf := append(m.held, p...)
	clean := make([]byte, 0, len(buf))
	i := 0
scan:
	for i < len(buf) {
		if m.first[buf[i]] {
			rest := buf[i:]
			for _, s := range m.patterns { // longest first
				if bytes.HasPrefix(rest, s.value) {
					clean = append(clean, "["+s.name+"]"...)
					i += len(s.value)
					continue scan
				}
				if len(rest) < len(s.value) && bytes.HasPrefix(s.value, rest) {
					break scan
				}
			}
		}
		clean = append(clean, buf[i])
		i++
	}
	m.held = append([]byte(nil), buf[i:]...)
	if len(clean) > 0 {
		if _, err := m.out.Write(clean); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// Flush writes held text. Most of a secret, cut off at the end, stays hidden.
func (m *secretMask) Flush() {
	m.mu.Lock()
	defer m.mu.Unlock()
	held := m.held
	m.held = nil
	if len(held) == 0 {
		return
	}
	if len(held) >= models.MinHiddenSecret {
		for _, s := range m.patterns {
			if bytes.HasPrefix(s.value, held) {
				held = []byte("[" + s.name + "]")
				break
			}
		}
	}
	_, _ = m.out.Write(held)
}

// errSecretInRelease marks a release that holds a build-only secret.
var errSecretInRelease = errors.New("a build-only secret is in the release")

// checkRelease fails when a file that would be released holds the exact value
// of one of the named variables. It never puts the value in the error.
func checkRelease(dir string, env, names []string) error {
	patterns := secretPatterns(env, names)
	if len(patterns) == 0 {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		var found string
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			found = findSecret([]byte(target), patterns)
		case d.Type().IsRegular():
			if found, err = findSecretInFile(p, patterns); err != nil {
				return err
			}
		}
		if found == "" {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		return fmt.Errorf("%w: %s contains the value of %s. Keep it out of the app's files. If the running app should have it, run: app2it env set --for both %s",
			errSecretInRelease, filepath.ToSlash(rel), found, found)
	})
}

func findSecret(b []byte, patterns []secretPattern) string {
	for _, s := range patterns {
		if bytes.Contains(b, s.value) {
			return s.name
		}
	}
	return ""
}

func findSecretInFile(path string, patterns []secretPattern) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	overlap := len(patterns[0].value) - 1 // the longest, so none is missed between reads
	buf := make([]byte, overlap+256<<10)
	kept := 0
	for {
		n, err := io.ReadFull(f, buf[kept:])
		if name := findSecret(buf[:kept+n], patterns); name != "" {
			return name, nil
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		kept = copy(buf, buf[len(buf)-overlap:])
	}
}
