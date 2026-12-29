package dbprov

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

// ErrDumpBusy means another export is running; Dumper runs one at a time.
var ErrDumpBusy = errors.New("another database export is running")

// ErrNoDumpProgram means this host has no pg_dump.
var ErrNoDumpProgram = errors.New("pg_dump is not installed")

// Dumper exports a project's database as gzipped SQL with pg_dump, logged in
// as the project's own role, so it can read nothing else on the cluster.
type Dumper struct {
	Path    string        // pg_dump; empty finds it in PATH
	Timeout time.Duration // of a whole export; default one hour
	// Quiet is how long the output may be silent before an empty gzip block is
	// sent, which keeps load balancers from closing the connection. Default 20
	// seconds.
	Quiet time.Duration

	mu sync.Mutex
}

// Dump writes db to the writer that start returns, calling flush after each
// piece. start is called once, when pg_dump has begun to answer or has been
// silent for Quiet; an error before that has written nothing.
//
// The gzip stream is closed only when pg_dump succeeds, so a reader that
// reaches a valid end of the file has the whole database.
func (d *Dumper) Dump(ctx context.Context, db *models.DatabaseResource, start func() io.Writer, flush func() error) error {
	program := d.Path
	if program == "" {
		program = "pg_dump"
	}
	program, err := exec.LookPath(program)
	if err != nil {
		return ErrNoDumpProgram
	}
	if !d.mu.TryLock() {
		return ErrDumpBusy
	}
	defer d.mu.Unlock()
	timeout, quiet := d.Timeout, d.Quiet
	if timeout <= 0 {
		timeout = time.Hour
	}
	if quiet <= 0 {
		quiet = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "app2it-dump-")
	if err != nil {
		return fmt.Errorf("export database: %w", err)
	}
	defer os.RemoveAll(dir)
	env, err := dumpEnv(db.ConnectionURL, dir)
	if err != nil {
		return fmt.Errorf("export database: %w", err)
	}
	cmd := exec.CommandContext(ctx, program, "--no-password", "--no-owner", "--no-privileges")
	cmd.Env = env
	cmd.WaitDelay = 5 * time.Second
	stderr := &tail{max: 4 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("export database: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start pg_dump: %w", err)
	}

	chunks := make(chan []byte)
	go func() {
		defer close(chunks)
		for {
			buf := make([]byte, 64<<10)
			n, err := stdout.Read(buf)
			if n > 0 {
				select {
				case chunks <- buf[:n]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	var gz *gzip.Writer
	send := func(p []byte) error {
		if gz == nil {
			gz, _ = gzip.NewWriterLevel(start(), gzip.BestSpeed) // the level is valid
		}
		if len(p) > 0 {
			_, err := gz.Write(p)
			return err
		}
		if err := gz.Flush(); err != nil {
			return err
		}
		return flush()
	}
	ticker := time.NewTicker(quiet)
	defer ticker.Stop()
	var sendErr error
	for open := true; open && sendErr == nil; {
		select {
		case p, ok := <-chunks:
			if open = ok; ok {
				sendErr = send(p)
			}
		case <-ticker.C:
			sendErr = send(nil)
		}
	}
	if sendErr != nil {
		cancel() // the reader left
	}
	for range chunks { // let the reading goroutine finish before Wait closes the pipe
	}
	waitErr := cmd.Wait()
	switch {
	case sendErr != nil:
		return fmt.Errorf("send database export: %w", sendErr)
	case ctx.Err() != nil:
		return fmt.Errorf("database export stopped: %w", ctx.Err())
	case waitErr != nil:
		return fmt.Errorf("pg_dump: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	case gz == nil:
		return errors.New("pg_dump wrote nothing")
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("send database export: %w", err)
	}
	return flush()
}

// dumpEnv is pg_dump's whole environment. The password is in a private file in
// dir, because other users of the host can read a process's arguments.
func dumpEnv(connectionURL, dir string) ([]string, error) {
	u, err := url.Parse(connectionURL)
	if err != nil || u.User == nil || u.Hostname() == "" {
		return nil, errors.New("the saved database URL is not valid") // never print it
	}
	password, _ := u.User.Password()
	passFile := filepath.Join(dir, "pgpass")
	line := "*:*:*:*:" + strings.NewReplacer(`\`, `\\`, `:`, `\:`).Replace(password) + "\n"
	if err := os.WriteFile(passFile, []byte(line), 0o600); err != nil {
		return nil, err
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "PGHOST=" + u.Hostname(), "PGPORT=" + port, "PGUSER=" + u.User.Username(),
		"PGDATABASE=" + strings.TrimPrefix(u.Path, "/"), "PGPASSFILE=" + passFile, "PGCONNECT_TIMEOUT=60", "PGAPPNAME=app2it-export"}
	if u.Query().Get("sslmode") == "disable" { // local development only
		return append(env, "PGSSLMODE=disable"), nil
	}
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, RDSCABundle, 0o600); err != nil {
		return nil, err
	}
	return append(env, "PGSSLMODE=verify-full", "PGSSLROOTCERT="+ca), nil
}

// tail keeps the last max bytes written to it.
type tail struct {
	bytes.Buffer
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.Buffer.Write(p)
	if extra := t.Len() - t.max; extra > 0 {
		t.Next(extra)
	}
	return len(p), nil
}
