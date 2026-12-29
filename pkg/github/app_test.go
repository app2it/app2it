package github

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub serves the endpoints the App uses and records requests.
type fakeGitHub struct {
	mu       sync.Mutex
	key      *rsa.PublicKey
	calls    []string
	tokens   int
	statuses []map[string]string
	comments map[int64]string
	nextID   int64
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
	auth := r.Header.Get("Authorization")
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.URL.Path == "/repos/acme/shop/installation" || r.URL.Path == "/repos/acme/none/installation":
		if !f.validJWT(strings.TrimPrefix(auth, "Bearer ")) {
			http.Error(w, `{"message":"bad jwt"}`, 401)
			return
		}
		if strings.Contains(r.URL.Path, "none") {
			http.Error(w, `{"message":"Not Found"}`, 404)
			return
		}
		w.Write([]byte(`{"id":42}`))
	case r.URL.Path == "/app/installations/42/access_tokens":
		if !f.validJWT(strings.TrimPrefix(auth, "Bearer ")) {
			http.Error(w, `{"message":"bad jwt"}`, 401)
			return
		}
		f.tokens++
		w.Write([]byte(`{"token":"ghs_test","expires_at":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`))
	case auth != "token ghs_test":
		http.Error(w, `{"message":"Bad credentials"}`, 401)
	case strings.HasPrefix(r.URL.Path, "/repos/acme/shop/statuses/"):
		var s map[string]string
		json.Unmarshal(body, &s)
		f.statuses = append(f.statuses, s)
		w.WriteHeader(201)
	case r.URL.Path == "/repos/acme/shop/contents/apps/my web/app2it.toml":
		w.Write([]byte(`{"type":"file","encoding":"base64","content":"W2dpdGh1\nYl0K\n"}`))
	case strings.HasPrefix(r.URL.Path, "/repos/acme/shop/contents/"):
		http.Error(w, `{"message":"Not Found"}`, 404)
	case r.URL.Path == "/repos/acme/shop/pulls":
		if r.URL.Query().Get("head") == "acme:feature/x" && r.URL.Query().Get("state") == "open" {
			w.Write([]byte(`[{"number":7}]`))
			return
		}
		w.Write([]byte(`[]`))
	case r.URL.Path == "/repos/acme/shop/issues/7/comments" && r.Method == http.MethodGet:
		var out []map[string]any
		for id, b := range f.comments {
			out = append(out, map[string]any{"id": id, "body": b})
		}
		json.NewEncoder(w).Encode(out)
	case r.URL.Path == "/repos/acme/shop/issues/7/comments" && r.Method == http.MethodPost:
		var c map[string]string
		json.Unmarshal(body, &c)
		f.nextID++
		f.comments[f.nextID] = c["body"]
		w.WriteHeader(201)
	case strings.HasPrefix(r.URL.Path, "/repos/acme/shop/issues/comments/") && r.Method == http.MethodPatch:
		var c map[string]string
		json.Unmarshal(body, &c)
		f.comments[1] = c["body"]
	default:
		http.Error(w, `{"message":"unexpected"}`, 418)
	}
}

func (f *fakeGitHub) validJWT(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(f.key, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss string `json:"iss"`
		Exp int64  `json:"exp"`
		Iat int64  `json:"iat"`
	}
	json.Unmarshal(claims, &c)
	now := time.Now().Unix()
	return c.Iss == "123" && c.Exp > now && c.Exp-c.Iat <= 600 && c.Iat <= now
}

func newTestApp(t *testing.T) (*App, *fakeGitHub) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	f := &fakeGitHub{key: &key.PublicKey, comments: map[int64]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	app, err := NewApp(123, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return app, f
}

func TestAppInstallationsStatusesAndComments(t *testing.T) {
	ctx := context.Background()
	app, gh := newTestApp(t)
	if id, err := app.Installation(ctx, "acme/shop"); err != nil || id != 42 {
		t.Fatalf("installation = %d, %v", id, err)
	}
	if _, err := app.Installation(ctx, "acme/none"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("not installed: %v", err)
	}
	if _, err := app.Installation(ctx, "../etc"); err == nil {
		t.Fatal("invalid repository accepted")
	}

	long := strings.Repeat("x", 200)
	for i := 0; i < 2; i++ {
		if err := app.SetStatus(ctx, 42, "acme/shop", "abc", StateSuccess, "app2it/preview", long, "https://shop--x.example.test"); err != nil {
			t.Fatal(err)
		}
	}
	if gh.tokens != 1 {
		t.Fatalf("installation tokens minted = %d, want 1 (cached)", gh.tokens)
	}
	s := gh.statuses[0]
	if s["state"] != "success" || s["context"] != "app2it/preview" || len(s["description"]) != 140 || s["target_url"] == "" {
		t.Fatalf("status = %v", s)
	}

	prs, err := app.OpenPullRequests(ctx, 42, "acme/shop", "feature/x")
	if err != nil || len(prs) != 1 || prs[0] != 7 {
		t.Fatalf("prs = %v, %v", prs, err)
	}
	for _, body := range []string{"first", "first", "second"} {
		if err := app.UpsertComment(ctx, 42, "acme/shop", 7, "<!-- app2it-preview -->", body); err != nil {
			t.Fatal(err)
		}
	}
	if len(gh.comments) != 1 || gh.comments[1] != "<!-- app2it-preview -->\nsecond" {
		t.Fatalf("comments = %v", gh.comments)
	}
	posts, patches := 0, 0
	for _, c := range gh.calls {
		if strings.HasPrefix(c, "POST /repos/acme/shop/issues/7/comments") {
			posts++
		}
		if strings.HasPrefix(c, "PATCH ") {
			patches++
		}
	}
	if posts != 1 || patches != 1 {
		t.Fatalf("posts=%d patches=%d (an unchanged body must not be rewritten)", posts, patches)
	}
}

func TestVerifySignatureAndParse(t *testing.T) {
	secret := []byte("s3cret")
	body := []byte(`{"ref":"refs/heads/feature/x","after":"0123456789abcdef0123456789abcdef01234567","deleted":false,
		"repository":{"full_name":"acme/shop","clone_url":"https://github.com/acme/shop.git"},"sender":{"login":"ada"},"installation":{"id":42}}`)
	// sha256=HMAC(secret, body)
	good := "sha256=" + hmacHex(secret, body)
	if !VerifySignature(secret, body, good) {
		t.Fatal("valid signature rejected")
	}
	for _, bad := range []string{"", "sha1=abc", "sha256=zz", "sha256=" + hmacHex([]byte("other"), body)} {
		if VerifySignature(secret, body, bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	if VerifySignature(nil, body, good) {
		t.Error("an empty secret must reject everything")
	}
	p, err := ParsePush(body)
	if err != nil || p.Repo != "acme/shop" || p.Branch != "feature/x" || p.SHA == "" || p.Pusher != "ada" || p.Install != 42 || p.Deleted {
		t.Fatalf("push = %+v, %v", p, err)
	}
	del, _ := ParsePush([]byte(`{"ref":"refs/heads/x","after":"0000000000000000000000000000000000000000","deleted":true,"repository":{"full_name":"acme/shop"}}`))
	if !del.Deleted || del.SHA != "" {
		t.Fatalf("deletion = %+v", del)
	}
	tag, _ := ParsePush([]byte(`{"ref":"refs/tags/v1","after":"abc","repository":{"full_name":"acme/shop"}}`))
	if tag.Branch != "" {
		t.Fatalf("tag = %+v", tag)
	}
	if _, err := ParsePush([]byte(`{"repository":{"full_name":"bad"}}`)); err == nil {
		t.Fatal("invalid repository accepted")
	}
	pr, err := ParsePullRequest([]byte(`{"action":"opened","number":7,"pull_request":{"head":{"ref":"feature/x","repo":{"full_name":"fork/shop"}}},
		"repository":{"full_name":"acme/shop"},"installation":{"id":42}}`))
	if err != nil || pr.Action != "opened" || pr.Number != 7 || pr.Branch != "feature/x" || pr.HeadRepo != "fork/shop" {
		t.Fatalf("pr = %+v, %v", pr, err)
	}
}

func hmacHex(secret, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func TestFileReadsTheDefaultBranch(t *testing.T) {
	app, _ := newTestApp(t)
	got, err := app.File(context.Background(), 42, "acme/shop", "apps/my web/app2it.toml")
	if err != nil || string(got) != "[github]\n" {
		t.Fatalf("file = %q, %v", got, err)
	}
	if _, err := app.File(context.Background(), 42, "acme/shop", "app2it.toml"); !errors.Is(err, ErrNoFile) {
		t.Fatalf("missing file: %v", err)
	}
}
