package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/revlist"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

var errShallowUnsupported = errors.New("shallow fetches are not supported")

// uploadPack serves a stateless (HTTP) upload-pack request for clone and fetch.
//
// go-git's server session cannot be used directly here: it does not parse the
// client's "have" lines and fails when a client offers a commit the server does
// not have. Since multi_ack is not advertised, negotiation rounds without
// "done" are answered with NAK until the client sends its final request.
func (m *Manager) uploadPack(ctx context.Context, slug string, body io.Reader, w io.Writer) error {
	if !m.Exists(slug) {
		return ErrRepoNotFound
	}

	req := packp.NewUploadRequest()
	if err := req.Decode(body); err != nil {
		return fmt.Errorf("decode upload-pack request: %w", err)
	}
	if len(req.Shallows) > 0 || req.Depth != packp.DepthCommits(0) {
		return errShallowUnsupported
	}
	haves, done, err := decodeHaves(body)
	if err != nil {
		return err
	}

	enc := pktline.NewEncoder(w)
	if !done {
		return enc.EncodeString("NAK\n")
	}

	st := m.storage(slug)

	// Ignore haves the server does not know about; they are only hints.
	var common []plumbing.Hash
	for _, h := range haves {
		if st.HasEncodedObject(h) == nil {
			common = append(common, h)
		}
	}
	exclude, err := revlist.Objects(st, common, nil)
	if err != nil {
		return fmt.Errorf("walk common objects: %w", err)
	}
	objs, err := revlist.Objects(st, req.Wants, exclude)
	if err != nil {
		return fmt.Errorf("walk wanted objects: %w", err)
	}

	if err := enc.EncodeString("NAK\n"); err != nil {
		return err
	}
	window, err := deltaWindow(st, objs)
	if err != nil {
		return err
	}
	pw := &ctxWriter{ctx: ctx, w: w}
	if _, err := packfile.NewEncoder(pw, st, false).Encode(objs, window); err != nil {
		return fmt.Errorf("encode packfile: %w", err)
	}
	return nil
}

// deltaWindow returns how many objects to compare each one with when looking for
// deltas. Comparing loads whole objects, so when one is large, all are sent
// without deltas, straight from disk.
func deltaWindow(st *filesystem.Storage, objs []plumbing.Hash) (uint, error) {
	for _, h := range objs {
		size, err := st.EncodedObjectSize(h)
		if err != nil {
			return 0, fmt.Errorf("read size of %s: %w", h, err)
		}
		if size > largeObjectBytes {
			return 0, nil
		}
	}
	return 10, nil
}

// decodeHaves reads the "have" lines that follow the wants section and reports
// whether the client finished negotiation with "done".
func decodeHaves(r io.Reader) ([]plumbing.Hash, bool, error) {
	var haves []plumbing.Hash
	s := pktline.NewScanner(r)
	for s.Scan() {
		line := bytes.TrimSuffix(s.Bytes(), []byte("\n"))
		switch {
		case len(line) == 0:
			// Flush packet ending a batch of haves.
		case bytes.Equal(line, []byte("done")):
			return haves, true, nil
		case bytes.HasPrefix(line, []byte("have ")):
			h := plumbing.NewHash(string(line[len("have "):]))
			if h.IsZero() {
				return nil, false, fmt.Errorf("invalid have line %q", line)
			}
			haves = append(haves, h)
		default:
			return nil, false, fmt.Errorf("unexpected upload-pack line %q", line)
		}
	}
	return haves, false, s.Err()
}

// ctxWriter stops streaming a packfile once the request context is cancelled.
type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c *ctxWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}
