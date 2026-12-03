//go:build !windows

package tools

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A FIFO would block read_file forever, so checkPath must refuse it before
// any read happens. Windows has no portable way to create one in a test.
func TestNonRegularFileIsBlocked(t *testing.T) {
	root := t.TempDir()
	fifo := filepath.Join(root, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("cannot create fifo: %v", err)
	}

	r := NewRegistry().Restrict(root)
	err := r.CheckPath(fifo)
	if err == nil {
		t.Fatal("a fifo must be refused")
	}
	if !strings.Contains(err.Error(), fifo) || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("error must name the path and the reason: %v", err)
	}
}
