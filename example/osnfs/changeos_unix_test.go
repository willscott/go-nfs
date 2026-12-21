//go:build darwin || dragonfly || freebsd || linux || nacl || netbsd || openbsd || solaris

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-billy/v5/osfs"
)

func TestLinkWithinExport(t *testing.T) {
	dir := t.TempDir()
	fs := COS{osfs.New(dir)}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := fs.Link("/file", "/alias"); err != nil {
		t.Fatal(err)
	}
	a, err := fs.Lstat("file")
	if err != nil {
		t.Fatal(err)
	}
	b, err := fs.Lstat("alias")
	if err != nil || !os.SameFile(a, b) {
		t.Fatalf("alias: %v", err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := fs.Link("file", "outside/alias"); err == nil {
		t.Fatal("linked outside the export")
	}
}
