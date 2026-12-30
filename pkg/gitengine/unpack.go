package gitengine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

const (
	// DefaultMaxFileBytes caps one file in a push. go-git holds each pushed
	// object in memory at least once, so the largest file, and not the size of
	// the push, decides how much memory the server needs.
	DefaultMaxFileBytes int64 = 100 << 20
	// largeObjectBytes is the size from which objects are read from disk as
	// they are needed instead of being loaded whole.
	largeObjectBytes int64 = 8 << 20
)

var errFileTooLarge = errors.New("a file in this push is too large")

// storage opens slug's object storage.
func (m *Manager) storage(slug string) *filesystem.Storage {
	return filesystem.NewStorageWithOptions(osfs.New(m.RepoPath(slug)), cache.NewObjectLRUDefault(),
		filesystem.Options{LargeObjectThreshold: largeObjectBytes})
}

// unpack stores a pushed pack in slug's repository. The caller holds its lock.
//
// The pack goes to disk first and is checked in constant memory, so that a
// file over the limit, or a small push that inflates to a huge one, is refused
// before anything loads it.
func (m *Manager) unpack(slug string, st *filesystem.Storage, body io.Reader) error {
	objects := filepath.Join(m.RepoPath(slug), "objects")
	// Not the system's temporary folder, which may be held in memory.
	f, err := os.CreateTemp(objects, "tmp_push_")
	if err != nil {
		return err
	}
	defer f.Close()
	// Without a name it can't be left behind, even by a crash.
	if err := os.Remove(f.Name()); err != nil {
		return err
	}
	if _, err := io.Copy(f, body); err != nil {
		return err
	}
	large, refDeltas, err := checkPack(f, m.maxFileBytes)
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if large {
		// One at a time for the whole server, and give the memory back.
		m.largePush.Lock()
		defer m.largePush.Unlock()
		defer debug.FreeOSMemory()
	}
	if large && !refDeltas {
		return storePack(objects, st, f)
	}
	// A client may send a thin pack, whose delta bases are already in the
	// repository, although the server asks for complete ones. Only a parser
	// with the existing storage can resolve them. It
	// keeps several copies of each object in memory, so packs with large
	// objects come here only when they have to.
	parser, err := packfile.NewParserWithStorage(packfile.NewScanner(f), st)
	if err != nil {
		return err
	}
	_, err = parser.Parse()
	return err
}

// storePack adds a complete pack to the repository as it is, with an index.
func storePack(objects string, st *filesystem.Storage, pack io.Reader) (err error) {
	defer func() {
		if err == nil {
			return
		}
		// go-git leaves its copy behind after an error. The repository's lock
		// is held, so no other push is using one.
		left, _ := filepath.Glob(filepath.Join(objects, "pack", "tmp_pack_*"))
		for _, name := range left {
			_ = os.Remove(name)
		}
	}()
	w, err := st.PackfileWriter()
	if err != nil {
		return err
	}
	_, err = io.Copy(w, pack)
	return errors.Join(err, w.Close())
}

// checkPack reads the whole pack without keeping any object. It reports whether
// the pack has large objects, and whether it has deltas that name their base by
// hash, which may be outside the pack.
func checkPack(r io.ReadSeeker, limit int64) (large, refDeltas bool, err error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return false, false, err
	}
	scanner := packfile.NewScanner(r)
	_, count, err := scanner.Header()
	if err != nil {
		return false, false, err
	}
	for range count {
		h, err := scanner.NextObjectHeader()
		if err != nil {
			return false, false, err
		}
		if err := checkSize(h.Length, limit); err != nil {
			return false, false, err
		}
		size := h.Length
		start := &prefix{max: 20} // two sizes of up to 10 bytes each
		if _, _, err := scanner.NextObject(start); err != nil {
			return false, false, err
		}
		if h.Type.IsDelta() {
			refDeltas = refDeltas || h.Type == plumbing.REFDeltaObject
			// A delta starts with the size of its base and of its result.
			base, rest, ok := deltaSize(start.b)
			result, _, ok2 := deltaSize(rest)
			if !ok || !ok2 {
				return false, false, packfile.ErrInvalidDelta
			}
			if err := errors.Join(checkSize(base, limit), checkSize(result, limit)); err != nil {
				return false, false, err
			}
			size = max(size, base, result)
		}
		large = large || size > largeObjectBytes
	}
	return large, refDeltas, nil
}

func checkSize(size, limit int64) error {
	if size < 0 || size > limit {
		return fmt.Errorf("%w: the limit is %d MB for each file", errFileTooLarge, limit>>20)
	}
	return nil
}

// deltaSize decodes one little-endian base-128 number.
func deltaSize(b []byte) (size int64, rest []byte, ok bool) {
	for i, c := range b {
		if i == 9 { // more than 63 bits
			return 0, nil, false
		}
		size |= int64(c&0x7f) << (7 * i)
		if c&0x80 == 0 {
			return size, b[i+1:], true
		}
	}
	return 0, nil, false
}

// prefix keeps the first max bytes written to it and drops the rest.
type prefix struct {
	b   []byte
	max int
}

func (p *prefix) Write(b []byte) (int, error) {
	p.b = append(p.b, b[:min(len(b), p.max-len(p.b))]...)
	return len(b), nil
}
