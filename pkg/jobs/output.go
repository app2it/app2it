package jobs

import (
	"bytes"
	"strings"
	"sync"
)

// lineLimit is the longest line held back to be passed on whole.
const lineLimit = 4 << 10

// output keeps part of an app's answer, as text that is safe to store: its
// first max bytes, or its last ones when tail is set. onText, when set, gets
// each piece as it arrives: whole lines, but for very long ones.
type output struct {
	max    int
	tail   bool
	onText func(string)

	mu      sync.Mutex
	pending []byte
	text    string
	dropped int64
	last    string // the last line that isn't blank, or its end
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pending = append(o.pending, p...)
	end := bytes.LastIndexByte(o.pending, '\n') + 1
	if len(o.pending)-end > lineLimit {
		end = len(o.pending)
	}
	o.take(end)
	return len(p), nil
}

// Close takes in an unfinished last line.
func (o *output) Close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.take(len(o.pending))
}

func (o *output) take(n int) {
	if n == 0 {
		return
	}
	// Postgres refuses NUL and invalid UTF-8 in text.
	s := strings.ReplaceAll(strings.ToValidUTF8(string(o.pending[:n]), ""), "\x00", "")
	o.pending = append([]byte(nil), o.pending[n:]...)
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			o.last = line
		}
	}
	switch {
	case !o.tail:
		// Cut between characters.
		o.text += strings.ToValidUTF8(s[:min(len(s), max(0, o.max-len(o.text)))], "")
	case len(o.text)+len(s) > o.max:
		all := o.text + s
		cut := len(all) - o.max
		if i := strings.IndexByte(all[cut:], '\n'); i >= 0 && cut+i+1 < len(all) {
			cut += i + 1 // start at a whole line, unless only the end of one fits
		}
		o.text = strings.ToValidUTF8(all[cut:], "")
		o.dropped += int64(len(all) - len(o.text))
	default:
		o.text += s
	}
	if o.onText != nil {
		o.onText(s)
	}
}

func (o *output) kept() (string, int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text, o.dropped
}

func (o *output) lastLine() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.last
}
