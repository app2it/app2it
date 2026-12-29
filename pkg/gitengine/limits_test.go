package gitengine_test

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/gitengine"
)

// gzipPost sends body compressed, and checks that it is small on the wire.
func gzipPost(t *testing.T, url string, body []byte) (int, string) {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write(body)
	_ = zw.Close()
	if b.Len() > 1<<19 {
		t.Fatalf("the test's body is %d bytes", b.Len())
	}
	req, _ := http.NewRequest(http.MethodPost, url, &b)
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// pushBody is a push that creates branch x from a pack with one blob of size
// zeros, stored without compression.
func pushBody(size int) []byte {
	var b bytes.Buffer
	line := strings.Repeat("0", 40) + " " + strings.Repeat("3", 40) + " refs/heads/x\x00 report-status"
	fmt.Fprintf(&b, "%04x%s0000", len(line)+4, line)
	var pack bytes.Buffer
	pack.WriteString("PACK")
	_ = binary.Write(&pack, binary.BigEndian, []uint32{2, 1})
	head := byte(3<<4 | size&15) // a blob
	for rest := size >> 4; ; rest >>= 7 {
		if rest == 0 {
			pack.WriteByte(head)
			break
		}
		pack.WriteByte(head | 0x80)
		head = byte(rest & 0x7f)
	}
	zw, _ := zlib.NewWriterLevel(&pack, zlib.NoCompression)
	_, _ = zw.Write(make([]byte, size))
	_ = zw.Close()
	sum := sha1.Sum(pack.Bytes())
	b.Write(pack.Bytes())
	b.Write(sum[:])
	return b.Bytes()
}

// A small compressed body must not get past the size limits.
func TestRequestLimitsApplyAfterDecompression(t *testing.T) {
	_, url := startGitServer(t, gitengine.HandlerOptions{AutoCreate: true, MaxPushBytes: 1 << 20})
	g := newGitCLI(t)
	g.run(g.initRepo(), "push", url+"/git/shop", "HEAD:refs/heads/main")

	have := "0032have " + strings.Repeat("1", 40) + "\n"
	fetch := "0032want " + strings.Repeat("2", 40) + "\n0000" + strings.Repeat(have, 12<<20/len(have))
	if code, out := gzipPost(t, url+"/git/shop/git-upload-pack", []byte(fetch)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("fetch: %d %q, want 413", code, out)
	}
	if _, out := gzipPost(t, url+"/git/shop/git-receive-pack", pushBody(1000)); !strings.Contains(out, "unpack ok") {
		t.Errorf("small push: %q", out)
	}
	if _, out := gzipPost(t, url+"/git/shop/git-receive-pack", pushBody(2<<20)); !strings.Contains(out, "too large") {
		t.Errorf("large push: %q", out)
	}
}
