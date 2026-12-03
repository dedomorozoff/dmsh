package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindUnformatted(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.go")
	if err := os.WriteFile(good, []byte("package p\n\nfunc F() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.go")
	if err := os.WriteFile(bad, []byte("package p\nfunc  F( ){}\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := findUnformatted(dir)
	if len(got) != 1 || filepath.Base(got[0]) != "bad.go" {
		t.Fatalf("unformatted = %v", got)
	}
}

// Кеш модулей и прочие скрытые каталоги лежат внутри дерева на Windows-агентах:
// gofmt чужого исходника — не повод валить fmt-check проекта.
func TestFindUnformattedSkipsHiddenDirs(t *testing.T) {
	dir := t.TempDir()
	hidden := filepath.Join(dir, ".cache")
	if err := os.Mkdir(hidden, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hidden, "dep.go"), []byte("package p\nfunc  F( ){}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := findUnformatted(dir); len(got) != 0 {
		t.Fatalf("hidden directories must be skipped: %v", got)
	}
}
