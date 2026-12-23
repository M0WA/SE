package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveInRootSimple(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ResolveInRoot(root, "file.txt")
	if err != nil {
		t.Fatalf("ResolveInRoot: %v", err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(root, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestResolveInRootSubdir(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveInRoot(root, "a/b/c.txt")
	if err != nil {
		t.Fatalf("ResolveInRoot: %v", err)
	}
	realRoot, _ := filepath.EvalSymlinks(root)
	want := filepath.Join(realRoot, "a", "b", "c.txt")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestResolveInRootRootItself(t *testing.T) {
	root := t.TempDir()
	got, err := ResolveInRoot(root, ".")
	if err != nil {
		t.Fatalf("ResolveInRoot: %v", err)
	}
	realRoot, _ := filepath.EvalSymlinks(root)
	if got != realRoot {
		t.Errorf("got %q, want %q", got, realRoot)
	}
}

func TestResolveInRootTraversalRejected(t *testing.T) {
	root := t.TempDir()
	cases := []string{
		"../etc/passwd",
		"../../etc/passwd",
		"a/../../etc/passwd",
		"/etc/passwd", // still joined under root, but exercised for completeness
	}
	for _, rel := range cases {
		t.Run(rel, func(t *testing.T) {
			got, err := ResolveInRoot(root, rel)
			if rel == "/etc/passwd" {
				// filepath.Join appends this under root rather than
				// treating it as absolute -- it should resolve, just
				// safely inside root, never to the real /etc/passwd.
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				realRoot, _ := filepath.EvalSymlinks(root)
				if !withinRoot(realRoot, got) {
					t.Errorf("resolved path %q escaped root %q", got, realRoot)
				}
				return
			}
			if err == nil {
				t.Errorf("expected rejection for %q, got path %q", rel, got)
			}
		})
	}
}

func TestResolveInRootSymlinkLoop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks behave differently on windows")
	}
	root := t.TempDir()
	// a -> b -> a: filepath.EvalSymlinks on either fails with "too many
	// links", exercising resolveExistingPrefix's own EvalSymlinks error
	// path (distinct from ResolveInRoot's earlier check on root itself).
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}

	if _, err := ResolveInRoot(root, "a/file.txt"); err == nil {
		t.Fatal("expected an error resolving through a symlink loop")
	}
}

func TestResolveInRootSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks behave differently on windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	_, err := ResolveInRoot(root, "escape/secret.txt")
	if err == nil {
		t.Fatal("expected rejection of a path that escapes root via a symlink")
	}
}

func TestResolveInRootRootIsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks behave differently on windows")
	}
	realDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(realDir, "f.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	link := filepath.Join(parent, "root-link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatal(err)
	}

	got, err := ResolveInRoot(link, "f.txt")
	if err != nil {
		t.Fatalf("ResolveInRoot: %v", err)
	}
	realRoot, _ := filepath.EvalSymlinks(realDir)
	want := filepath.Join(realRoot, "f.txt")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestResolveInRootSelfSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks behave differently on windows")
	}
	root := t.TempDir()
	a := filepath.Join(root, "a")
	// a -> a: os.Lstat(a) succeeds (it's lstat of the symlink itself, not
	// a follow), but filepath.EvalSymlinks(a) fails resolving it (ELOOP)
	// -- exercises resolveExistingPrefix's EvalSymlinks-after-Lstat-
	// succeeded error path, distinct from TestResolveInRootSymlinkLoop's
	// two-hop loop (which fails earlier, at Lstat itself).
	if err := os.Symlink(a, a); err != nil {
		t.Fatal(err)
	}

	if _, err := ResolveInRoot(root, "a"); err == nil {
		t.Fatal("expected an error resolving a self-referential symlink")
	}
}

func TestResolveInRootEmptyArgs(t *testing.T) {
	if _, err := ResolveInRoot("", "a"); err == nil {
		t.Error("expected error for empty root")
	}
	if _, err := ResolveInRoot(t.TempDir(), ""); err == nil {
		t.Error("expected error for empty rel")
	}
}

func TestResolveInRootBadRoot(t *testing.T) {
	if _, err := ResolveInRoot("/no/such/root/dir", "a"); err == nil {
		t.Error("expected error for a nonexistent allowlist root")
	}
}

func TestWithinRoot(t *testing.T) {
	cases := []struct {
		root, path string
		want       bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/bc", false},
		{"/a/b", "/a", false},
	}
	for _, tc := range cases {
		if got := withinRoot(tc.root, tc.path); got != tc.want {
			t.Errorf("withinRoot(%q, %q) = %v, want %v", tc.root, tc.path, got, tc.want)
		}
	}
}
