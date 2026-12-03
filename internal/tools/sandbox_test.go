package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Новый файл за симлинком, который ведёт из корня наружу, должен быть
// отвергнут: файла ещё нет, поэтому проверяется ближайший существующий
// родитель — иначе проверка корней обходится симлинком.
func TestNewFileBehindSymlinkOutsideRootIsBlocked(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	r := NewRegistry().Restrict(root)
	if err := r.CheckPath(filepath.Join(link, "new.txt")); err == nil {
		t.Fatal("a new file behind a symlink leaving the root must be refused")
	}
}

// Симлинк внутри корня не мешает: новый файл за ним остаётся в корне.
func TestNewFileBehindSymlinkInsideRootIsAllowed(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	r := NewRegistry().Restrict(root)
	if err := r.CheckPath(filepath.Join(link, "new.txt")); err != nil {
		t.Fatalf("new file through a link inside the root: %v", err)
	}
}

func TestReadFileOutsideRootsIsBlocked(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := NewRegistry().Restrict(root)
	res := decodeResult(t, r.Call(context.Background(), NameReadFile, mustJSON(t, ReadFileArgs{Path: secret})))
	if res.OK {
		t.Fatalf("read outside sandbox must fail: %+v", res)
	}
	if !strings.Contains(res.Error, "outside the allowed roots") {
		t.Fatalf("unexpected error: %+v", res)
	}
}

func TestListDirOutsideRootsIsBlocked(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	r := NewRegistry().Restrict(root)
	res := decodeResult(t, r.Call(context.Background(), NameListDir, mustJSON(t, ListDirArgs{Path: outside})))
	if res.OK {
		t.Fatalf("list outside sandbox must fail: %+v", res)
	}
	if !strings.Contains(res.Error, "outside the allowed roots") {
		t.Fatalf("unexpected error: %+v", res)
	}
}

func TestReadFileInsideRootIsAllowed(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "note.txt")
	if err := os.WriteFile(path, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := NewRegistry().Restrict(root)
	res := decodeResult(t, r.Call(context.Background(), NameReadFile, mustJSON(t, ReadFileArgs{Path: path})))
	if !res.OK || !strings.Contains(res.Content, "ok") {
		t.Fatalf("read inside sandbox must work: %+v", res)
	}
}

func TestUnrestrictedRegistryAllowsAnyReadablePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewRegistry() // без Restrict — совместимость с прямыми вызовами
	res := decodeResult(t, r.Call(context.Background(), NameReadFile, mustJSON(t, ReadFileArgs{Path: path})))
	if !res.OK {
		t.Fatalf("unrestricted registry must read: %+v", res)
	}
}

func TestSymlinkEscapeIsBlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require extra privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "leak.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}

	r := NewRegistry().Restrict(root)
	res := decodeResult(t, r.Call(context.Background(), NameReadFile, mustJSON(t, ReadFileArgs{Path: link})))
	if res.OK {
		t.Fatalf("symlink escape must fail: %+v", res)
	}
}

// Sensitive credential trees are refused inside an allowed root even though
// the root itself (a temp home) is allowed; ordinary files stay readable.
func TestCheckPathSensitiveAndSpecialPaths(t *testing.T) {
	home := t.TempDir()
	for _, dir := range []string{".ssh", ".aws", ".config/gh", ".config/app", "Documents"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{".ssh/id_ed25519", ".aws/credentials", ".config/gh/hosts.yml", ".config/app/settings.json", "Documents/notes.txt"} {
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(file)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r := NewRegistry().Restrict(home)
	cases := []struct {
		name string
		path string
		want string // error substring; empty means the path must be allowed
	}{
		{"ssh key", filepath.Join(home, ".ssh", "id_ed25519"), "sensitive directory .ssh"},
		{"aws credentials", filepath.Join(home, ".aws", "credentials"), "sensitive directory .aws"},
		{"gh token", filepath.Join(home, ".config", "gh", "hosts.yml"), "sensitive directory .config/gh"},
		{"home directory", home, ""},
		{"plain file under home", filepath.Join(home, "Documents", "notes.txt"), ""},
		{"other config", filepath.Join(home, ".config", "app", "settings.json"), ""},
		{"similar name", filepath.Join(home, ".ssh-backup", "notes.txt"), ""},
		{"dev null", "/dev/null", "device"},
		{"windows pipe", `\\.\pipe\x`, "Windows device path"},
		{"reserved name", `C:\tmp\CON`, "reserved device name CON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := r.CheckPath(tc.path)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("CheckPath(%q) = %v, want allowed", tc.path, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("CheckPath(%q) allowed, want %q", tc.path, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("CheckPath(%q) = %q, want %q", tc.path, err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("CheckPath(%q) error does not name the path: %q", tc.path, err)
			}
		})
	}
}

func TestSensitiveMatchIsCaseInsensitiveOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths are case-insensitive")
	}
	if got := sensitiveMatch(`C:\Users\x\.SSH\id_ed25519`); got != ".ssh" {
		t.Fatalf("sensitiveMatch = %q, want .ssh", got)
	}
}

func TestReservedDeviceNameVariantsOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DOS suffixes are only special on Windows")
	}
	r := NewRegistry().Restrict(t.TempDir())
	for _, path := range []string{`C:\tmp\con.txt`, `C:\tmp\NUL:`} {
		err := r.CheckPath(path)
		if err == nil || !strings.Contains(err.Error(), "reserved device name") {
			t.Fatalf("CheckPath(%q) = %v, want a reserved-name refusal", path, err)
		}
	}
}

// Without Restrict ordinary paths stay unrestricted, but devices and DOS
// names are never legitimate file-tool targets.
func TestUnrestrictedRegistryRefusesDevices(t *testing.T) {
	r := NewRegistry()
	for _, path := range []string{`\\.\pipe\x`, "/dev/null", `C:\tmp\NUL`} {
		if err := r.CheckPath(path); err == nil {
			t.Fatalf("CheckPath(%q) allowed a device path", path)
		}
	}
}

// A path outside the roots keeps saying so, even if it looks sensitive.
func TestOutsideRootKeepsOutsideError(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), ".ssh", "id_ed25519")
	r := NewRegistry().Restrict(root)
	err := r.CheckPath(outside)
	if err == nil || !strings.Contains(err.Error(), "outside the allowed roots") {
		t.Fatalf("CheckPath = %v, want an outside-roots error", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
