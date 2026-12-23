package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveInRoot resolves rel -- a path supplied by a job, which may be
// relative or absolute, and may not exist yet (e.g. a write_file target) --
// against root, returning the real, symlink-resolved absolute path once
// verified it falls inside root.
//
// This deliberately does not just string-prefix-check the joined path (the
// exact class of bug called out in this repo's own nginx-routing gotcha,
// applied here to a filesystem path instead of a URL path): a naive prefix
// check is defeated by a symlink inside root pointing outside it (e.g.
// root/escape -> /etc), since the *joined* path still lexically starts with
// root right up until the symlink is actually followed. Every path
// component that exists on disk is resolved via filepath.EvalSymlinks
// before the containment check runs; only the as-yet-nonexistent suffix
// (for a file not created yet) is taken as given, since it cannot itself be
// a symlink.
func ResolveInRoot(root, rel string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("no allowlist root configured")
	}
	if rel == "" {
		return "", fmt.Errorf("path must not be empty")
	}

	realRoot, err := filepath.EvalSymlinks(filepath.Clean(root))
	if err != nil {
		return "", fmt.Errorf("resolving allowlist root %q: %w", root, err)
	}

	// filepath.Join cleans its result, collapsing any ".." in rel -- an
	// absolute rel is simply appended under root (Join does not treat a
	// leading "/" in a later argument as overriding the earlier ones), so
	// there is no way for rel alone to lexically escape realRoot here; the
	// real risk handled below is a symlink actually followed during
	// resolution.
	joined := filepath.Join(realRoot, rel)
	if !withinRoot(realRoot, joined) {
		return "", fmt.Errorf("path %q escapes the allowlist root", rel)
	}

	resolved, err := resolveExistingPrefix(joined)
	if err != nil {
		return "", fmt.Errorf("resolving path %q: %w", rel, err)
	}
	if !withinRoot(realRoot, resolved) {
		return "", fmt.Errorf("path %q escapes the allowlist root via a symlink", rel)
	}
	return resolved, nil
}

// withinRoot reports whether path is root itself or a descendant of it.
func withinRoot(root, path string) bool {
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}

// resolveExistingPrefix returns path with every existing leading directory
// component resolved through symlinks, leaving any trailing components that
// don't exist yet untouched (they can't be symlinks if they don't exist).
// path must already be filepath.Clean'd (filepath.Join's result already is).
func resolveExistingPrefix(path string) (string, error) {
	var trailing []string
	cur := path
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(trailing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, trailing[i])
			}
			return resolved, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			// Reached the filesystem root without finding anything that
			// exists -- shouldn't happen in practice since the allowlist
			// root itself was already confirmed to exist by the caller,
			// but fail closed rather than return an unresolved path.
			return "", fmt.Errorf("no existing ancestor directory found for %q", path)
		}
		trailing = append(trailing, filepath.Base(cur))
		cur = parent
	}
}
