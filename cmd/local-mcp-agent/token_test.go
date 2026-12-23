package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// failingReader is an io.Reader that always errors -- used elsewhere in
// this package's tests (tlscert_test.go) to force crypto/rand-backed
// generation to fail deterministically by swapping crypto/rand.Reader.
//
// Not used to test generateToken's own crand.Read failure path: as of the
// Go version this repo builds with, crypto/rand.Read's failure handling
// is a fatal, unrecoverable runtime error (crypto/rand: failed to read
// random data), not a returned error -- it cannot be caught by a test, and
// does not go through the swappable crypto/rand.Reader variable at all.
// That branch is accordingly untestable and, in practice, unreachable.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("forced rand failure") }

func TestResolveTokenExplicit(t *testing.T) {
	tok, generated, err := ResolveToken("explicit-token", "")
	if err != nil {
		t.Fatalf("ResolveToken: %v", err)
	}
	if tok != "explicit-token" || generated {
		t.Errorf("got (%q, %v), want (%q, false)", tok, generated, "explicit-token")
	}
}

func TestResolveTokenNoCfgNoFile(t *testing.T) {
	_, _, err := ResolveToken("", "")
	if err == nil {
		t.Fatal("expected error with no token and no token file, got nil")
	}
}

func TestResolveTokenGeneratesAndPersists(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "nested", "token")

	tok1, generated1, err := ResolveToken("", tokenFile)
	if err != nil {
		t.Fatalf("ResolveToken (first run): %v", err)
	}
	if !generated1 {
		t.Error("expected generated=true on first run")
	}
	if len(tok1) != tokenBytes*2 {
		t.Errorf("generated token length = %d, want %d (hex of %d bytes)", len(tok1), tokenBytes*2, tokenBytes)
	}

	info, err := os.Stat(tokenFile)
	if err != nil {
		t.Fatalf("stat token file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("token file mode = %o, want 0600", perm)
	}

	// Second run (simulating a restart) must reuse the same token, not
	// regenerate.
	tok2, generated2, err := ResolveToken("", tokenFile)
	if err != nil {
		t.Fatalf("ResolveToken (second run): %v", err)
	}
	if generated2 {
		t.Error("expected generated=false on second run (token file already exists)")
	}
	if tok2 != tok1 {
		t.Errorf("token changed across runs: %q != %q", tok2, tok1)
	}
}

func TestResolveTokenEmptyFileRegenerates(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("   \n"), 0o600); err != nil {
		t.Fatalf("writing empty token file: %v", err)
	}

	tok, generated, err := ResolveToken("", tokenFile)
	if err != nil {
		t.Fatalf("ResolveToken: %v", err)
	}
	if !generated {
		t.Error("expected generated=true for a blank/whitespace-only existing token file")
	}
	if tok == "" {
		t.Error("expected a non-empty generated token")
	}
}

func TestResolveTokenFileUnreadable(t *testing.T) {
	dir := t.TempDir()
	// A directory where a plain file is expected makes os.ReadFile fail
	// with something other than IsNotExist.
	tokenFile := filepath.Join(dir, "token")
	if err := os.Mkdir(tokenFile, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	_, _, err := ResolveToken("", tokenFile)
	if err == nil {
		t.Fatal("expected error reading a token \"file\" that is actually a directory")
	}
}

func TestResolveTokenMkdirFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := ResolveToken("", filepath.Join(blocker, "token"))
	if err == nil {
		t.Fatal("expected an error when the token file's directory can't be created")
	}
}

func TestCheckToken(t *testing.T) {
	cases := []struct {
		name      string
		want      string
		candidate string
		match     bool
	}{
		{"equal", "abc123", "abc123", true},
		{"different", "abc123", "abc124", false},
		{"different length", "abc123", "abc1234", false},
		{"empty want", "", "abc123", false},
		{"empty candidate", "abc123", "", false},
		{"both empty", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CheckToken(tc.want, tc.candidate); got != tc.match {
				t.Errorf("CheckToken(%q, %q) = %v, want %v", tc.want, tc.candidate, got, tc.match)
			}
		})
	}
}
