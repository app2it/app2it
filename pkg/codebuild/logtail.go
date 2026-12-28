package codebuild

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/app2it/app2it/pkg/buildvm"
)

// maxLine bounds how much of an unfinished line is held.
const maxLine = 64 << 10

// logTail copies the lines between the agent's start and end markers. The
// rest is CodeBuild's own output. Only the agent, as root, knows the marker,
// so a build can't forge its outcome.
type logTail struct {
	marker    string
	out       io.Writer
	remaining int
	started   bool
	outcome   *buildvm.Outcome
	partial   string
}

func (t *logTail) write(s string) error {
	t.partial += s
	for t.outcome == nil {
		i := strings.IndexByte(t.partial, '\n')
		if i < 0 {
			if len(t.partial) > maxLine && t.started {
				i = maxLine - 1 // pass a very long line on in pieces
			} else {
				return nil
			}
		}
		line := t.partial[:i+1]
		t.partial = t.partial[i+1:]
		if err := t.line(line); err != nil {
			return err
		}
	}
	return nil
}

func (t *logTail) line(line string) error {
	text := strings.TrimRight(line, "\r\n")
	if !t.started {
		t.started = text == buildvm.StartLine(t.marker)
		return nil
	}
	if report, ok := strings.CutPrefix(text, buildvm.EndPrefix(t.marker)); ok {
		var o buildvm.Outcome
		if err := json.Unmarshal([]byte(report), &o); err != nil {
			o.Error = "the build VM sent an unreadable report"
		}
		t.outcome = &o
		return nil
	}
	if t.remaining <= 0 {
		return nil
	}
	if len(line) >= t.remaining {
		line = line[:t.remaining] + "\n# build output truncated\n"
		t.remaining = 0
	} else {
		t.remaining -= len(line)
	}
	_, err := io.WriteString(t.out, line)
	return err
}
