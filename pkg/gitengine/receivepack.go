package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/sideband"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// Rejection reasons reported back to the git client, mirroring git's own wording.
var (
	errStaleRef         = errors.New("stale info")
	errRefExists        = errors.New("already exists")
	errMissingObject    = errors.New("missing necessary objects")
	errNotCommit        = errors.New("branch must point to a commit")
	errDeleteCurrent    = errors.New("refusing to delete the current branch")
	errUnpackFailed     = errors.New("unpacker error")
	errInvalidRefName   = errors.New("funny refname")
	errInvalidRefAction = errors.New("invalid command")
)

// RefUpdate is the outcome of a single ref update command within a push.
type RefUpdate struct {
	Name plumbing.ReferenceName
	Old  plumbing.Hash
	New  plumbing.Hash
	Err  error
}

// Action reports whether the update created, updated, or deleted the ref.
func (u RefUpdate) Action() packp.Action {
	return (&packp.Command{Name: u.Name, Old: u.Old, New: u.New}).Action()
}

// receivePackResult holds what a push changed and how to report it to the client.
type receivePackResult struct {
	caps    *capability.List
	updates []RefUpdate
	unpack  error
}

// receivePack decodes a receive-pack request, stores its packfile, and applies
// the ref updates under the repository lock. Each update is checked against
// the ref's current value so a stale push can never overwrite newer commits.
func (m *Manager) receivePack(ctx context.Context, slug string, body io.Reader) (*receivePackResult, error) {
	if !m.Exists(slug) {
		return nil, ErrRepoNotFound
	}

	req := packp.NewReferenceUpdateRequest()
	if err := req.Decode(body); err != nil {
		return nil, fmt.Errorf("decode receive-pack request: %w", err)
	}

	unlock := m.lock(slug)
	defer unlock()

	st := filesystem.NewStorage(osfs.New(m.RepoPath(slug)), cache.NewObjectLRUDefault())
	res := &receivePackResult{caps: req.Capabilities}

	// The client omits the packfile when every command is a delete.
	if needsPackfile(req.Commands) {
		pack := &ctxReader{ctx: ctx, r: req.Packfile}
		// Git normally sends thin packs whose delta bases are already in the
		// repository. UpdateObjectStorage selects filesystem's PackfileWriter,
		// which indexes without access to those bases. Parse with the existing
		// storage explicitly so subsequent pushes can resolve external deltas.
		parser, err := packfile.NewParserWithStorage(packfile.NewScanner(pack), st)
		if err == nil {
			_, err = parser.Parse()
		}
		if err != nil {
			res.unpack = fmt.Errorf("unpack: %w", err)
		}
	}

	head, err := st.Reference(plumbing.HEAD)
	if err != nil {
		return nil, fmt.Errorf("read HEAD: %w", err)
	}

	for _, cmd := range req.Commands {
		u := RefUpdate{Name: cmd.Name, Old: cmd.Old, New: cmd.New}
		if res.unpack != nil {
			u.Err = errUnpackFailed
		} else {
			u.Err = applyCommand(st, head, cmd)
		}
		res.updates = append(res.updates, u)
	}
	return res, nil
}

func needsPackfile(cmds []*packp.Command) bool {
	for _, c := range cmds {
		if c.Action() != packp.Delete {
			return true
		}
	}
	return false
}

func applyCommand(st *filesystem.Storage, head *plumbing.Reference, cmd *packp.Command) error {
	if !strings.HasPrefix(cmd.Name.String(), "refs/") || cmd.Name.Validate() != nil {
		return errInvalidRefName
	}

	current, err := st.Reference(cmd.Name)
	switch {
	case errors.Is(err, plumbing.ErrReferenceNotFound):
		current = nil
	case err != nil:
		return fmt.Errorf("read ref: %w", err)
	}

	switch cmd.Action() {
	case packp.Create:
		if current != nil {
			return errRefExists
		}
	case packp.Update, packp.Delete:
		if current == nil || current.Hash() != cmd.Old {
			return errStaleRef
		}
	default:
		return errInvalidRefAction
	}

	if cmd.Action() == packp.Delete {
		if head.Type() == plumbing.SymbolicReference && head.Target() == cmd.Name {
			return errDeleteCurrent
		}
		return st.RemoveReference(cmd.Name)
	}

	if _, err := st.EncodedObject(plumbing.AnyObject, cmd.New); err != nil {
		return errMissingObject
	}
	if cmd.Name.IsBranch() {
		if _, err := object.GetCommit(st, cmd.New); err != nil {
			return errNotCommit
		}
	}
	return st.CheckAndSetReference(plumbing.NewHashReference(cmd.Name, cmd.New), current)
}

// writeReport sends the push outcome to the client. Messages are shown as
// "remote:" lines when the client negotiated a sideband channel.
func (r *receivePackResult) writeReport(w io.Writer, messages []string) error {
	var band *sideband.Muxer
	switch {
	case r.caps.Supports(capability.Sideband64k):
		band = sideband.NewMuxer(sideband.Sideband64k, w)
	case r.caps.Supports(capability.Sideband):
		band = sideband.NewMuxer(sideband.Sideband, w)
	}

	// Like git's own hook output, messages are sent even when the client asked
	// for "quiet", which only suppresses progress meters.
	statusOut := w
	if band != nil {
		for _, msg := range messages {
			if _, err := band.WriteChannel(sideband.ProgressMessage, []byte(msg+"\n")); err != nil {
				return err
			}
		}
		statusOut = band
	}

	if r.caps.Supports(capability.ReportStatus) {
		if err := r.reportStatus().Encode(statusOut); err != nil {
			return err
		}
	}

	if band != nil {
		return pktline.NewEncoder(w).Flush()
	}
	return nil
}

func (r *receivePackResult) reportStatus() *packp.ReportStatus {
	rs := packp.NewReportStatus()
	rs.UnpackStatus = "ok"
	if r.unpack != nil {
		rs.UnpackStatus = r.unpack.Error()
	}
	for _, u := range r.updates {
		status := "ok"
		if u.Err != nil {
			status = u.Err.Error()
		}
		rs.CommandStatuses = append(rs.CommandStatuses, &packp.CommandStatus{
			ReferenceName: u.Name,
			Status:        status,
		})
	}
	return rs
}

// receivePackCapabilities extends go-git's receive-pack capabilities with
// sideband support so push hooks can print messages to the developer.
func receivePackCapabilities(c *capability.List) error {
	if err := c.Set(capability.Sideband64k); err != nil {
		return err
	}
	return c.Set(capability.Quiet)
}

// ctxReader stops reading a push body once the request context is cancelled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
