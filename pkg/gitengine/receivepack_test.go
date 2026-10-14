package gitengine

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// fixture is a bare repository with commits stored directly through go-git.
type fixture struct {
	t   *testing.T
	mgr *Manager
	st  *filesystem.Storage
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.EnsureRepo("demo"); err != nil {
		t.Fatal(err)
	}
	st := filesystem.NewStorage(osfs.New(mgr.RepoPath("demo")), cache.NewObjectLRUDefault())
	return &fixture{t: t, mgr: mgr, st: st}
}

// commit stores a commit with an empty tree and returns its hash.
func (f *fixture) commit(msg string, parents ...plumbing.Hash) plumbing.Hash {
	f.t.Helper()
	treeObj := f.st.NewEncodedObject()
	if err := (&object.Tree{}).Encode(treeObj); err != nil {
		f.t.Fatal(err)
	}
	tree, err := f.st.SetEncodedObject(treeObj)
	if err != nil {
		f.t.Fatal(err)
	}
	sig := object.Signature{Name: "Dev", Email: "dev@example.com", When: time.Unix(1700000000, 0)}
	c := &object.Commit{Author: sig, Committer: sig, Message: msg, TreeHash: tree, ParentHashes: parents}
	obj := f.st.NewEncodedObject()
	if err := c.Encode(obj); err != nil {
		f.t.Fatal(err)
	}
	h, err := f.st.SetEncodedObject(obj)
	if err != nil {
		f.t.Fatal(err)
	}
	return h
}

func (f *fixture) setRef(name string, h plumbing.Hash) {
	f.t.Helper()
	if err := f.st.SetReference(plumbing.NewHashReference(plumbing.ReferenceName(name), h)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) ref(name string) plumbing.Hash {
	f.t.Helper()
	r, err := f.st.Reference(plumbing.ReferenceName(name))
	if err != nil {
		f.t.Fatal(err)
	}
	return r.Hash()
}

// push sends commands with an empty packfile; the objects already exist.
func (f *fixture) push(cmds ...*packp.Command) *receivePackResult {
	f.t.Helper()
	var pack bytes.Buffer
	if _, err := packfile.NewEncoder(&pack, f.st, false).Encode(nil, 10); err != nil {
		f.t.Fatal(err)
	}
	req := packp.NewReferenceUpdateRequest()
	if err := req.Capabilities.Set(capability.ReportStatus); err != nil {
		f.t.Fatal(err)
	}
	req.Commands = cmds
	req.Packfile = nopCloser{&pack}

	var body bytes.Buffer
	if err := req.Encode(&body); err != nil {
		f.t.Fatal(err)
	}
	res, err := f.mgr.receivePack(context.Background(), "demo", &body)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

type nopCloser struct{ *bytes.Buffer }

func (nopCloser) Close() error { return nil }

func TestReceivePackRejectsStaleUpdate(t *testing.T) {
	f := newFixture(t)
	a := f.commit("a")
	b := f.commit("b", a)
	c := f.commit("c", a)
	f.setRef("refs/heads/main", b)

	// Client believes main is still at a, but another push moved it to b.
	res := f.push(&packp.Command{Name: "refs/heads/main", Old: a, New: c})
	if err := res.updates[0].Err; !errors.Is(err, errStaleRef) {
		t.Fatalf("err = %v, want %v", err, errStaleRef)
	}
	if got := f.ref("refs/heads/main"); got != b {
		t.Fatalf("main = %s, want unchanged %s", got, b)
	}
}

func TestReceivePackCommandValidation(t *testing.T) {
	f := newFixture(t)
	a := f.commit("a")
	f.setRef("refs/heads/main", a)
	missing := plumbing.NewHash("1111111111111111111111111111111111111111")

	tests := []struct {
		name string
		cmd  *packp.Command
		want error
	}{
		{"create existing ref", &packp.Command{Name: "refs/heads/main", New: a}, errRefExists},
		{"missing object", &packp.Command{Name: "refs/heads/feature", New: missing}, errMissingObject},
		{"delete unknown ref", &packp.Command{Name: "refs/heads/nope", Old: a}, errStaleRef},
		{"ref outside refs/", &packp.Command{Name: "HEAD", Old: a, New: a}, errInvalidRefName},
		{"delete current branch", &packp.Command{Name: "refs/heads/main", Old: a}, errDeleteCurrent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := f.push(tt.cmd)
			if err := res.updates[0].Err; !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestReceivePackConcurrentPushesToSameRef(t *testing.T) {
	f := newFixture(t)
	base := f.commit("base")
	f.setRef("refs/heads/main", base)

	const n = 8
	tips := make([]plumbing.Hash, n)
	for i := range tips {
		tips[i] = f.commit(string(rune('a'+i)), base)
	}

	var wg sync.WaitGroup
	results := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := f.push(&packp.Command{Name: "refs/heads/main", Old: base, New: tips[i]})
			results[i] = res.updates[0].Err
		}()
	}
	wg.Wait()

	winners := 0
	var winner plumbing.Hash
	for i, err := range results {
		if err == nil {
			winners++
			winner = tips[i]
		} else if !errors.Is(err, errStaleRef) {
			t.Errorf("push %d: unexpected error %v", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("expected exactly one push to win, got %d", winners)
	}
	if got := f.ref("refs/heads/main"); got != winner {
		t.Fatalf("main = %s, want winning push %s", got, winner)
	}
}
