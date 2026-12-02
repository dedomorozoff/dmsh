package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func newFileEditSession(t *testing.T, ap toolApprover) (*session, string) {
	t.Helper()
	dir := t.TempDir()
	s := newToolSession(t, &captureEngine{})
	s.cfg.DryRun = false
	s.cfg.AuditFile = ""
	s.cfg.HistoryFile = ""
	s.approver = ap
	// Register the file-editing schemas exactly like newToolRegistry does.
	s.tools.Register(tools.WriteFileSpec(), func(context.Context, string) (string, error) { return "", nil })
	s.tools.Register(tools.EditFileSpec(), func(context.Context, string) (string, error) { return "", nil })
	return s, dir
}

func TestWriteFileToolCreatesFileAndAsksApproval(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	path := filepath.Join(dir, "note.txt")

	call := llm.ToolCall{ID: "w1", Name: tools.NameWriteFile, Arguments: `{"path":` + jsonStr(path) + `,"content":"hello\nworld"}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runWriteFileTool(context.Background(), call, &out))
	if !res.OK {
		t.Fatalf("write failed: %+v", res)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "hello\nworld" {
		t.Fatalf("file content = %q, %v", data, err)
	}
	if ap.calls != 1 || ap.req.Kind != approvalFilePatch {
		t.Fatalf("approval request = %+v", ap.req)
	}
	if ap.req.Diff == "" {
		t.Fatalf("file patch approval must include a diff")
	}
}

func TestEditFileToolExactReplacement(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	path := filepath.Join(dir, "main.go")
	os.WriteFile(path, []byte("package main\nfunc main() {}\n"), 0o644)

	call := llm.ToolCall{ID: "e1", Name: tools.NameEditFile, Arguments: `{"path":` + jsonStr(path) + `,"find":"func main() {}","replace":"func main() { println(1) }"}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runEditFileTool(context.Background(), call, &out))
	if !res.OK {
		t.Fatalf("edit failed: %+v", res)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "package main\nfunc main() { println(1) }\n" {
		t.Fatalf("content = %q", data)
	}
}

func TestEditFileToolRejectsMissingFind(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	path := filepath.Join(dir, "a.txt")
	os.WriteFile(path, []byte("hello"), 0o644)

	call := llm.ToolCall{ID: "e1", Name: tools.NameEditFile, Arguments: `{"path":` + jsonStr(path) + `,"find":"nope","replace":"x"}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runEditFileTool(context.Background(), call, &out))
	if res.OK {
		t.Fatalf("missing find must fail: %+v", res)
	}
}

func TestEditFileToolRequiresUniqueMatchUnlessReplaceAll(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	path := filepath.Join(dir, "a.txt")
	os.WriteFile(path, []byte("x x x"), 0o644)

	call := llm.ToolCall{ID: "e1", Name: tools.NameEditFile, Arguments: `{"path":` + jsonStr(path) + `,"find":"x","replace":"y"}`}
	var out strings.Builder
	if res := decodeToolResult(t, s.runEditFileTool(context.Background(), call, &out)); res.OK {
		t.Fatalf("multiple matches must fail without replace_all: %+v", res)
	}

	call.Arguments = `{"path":` + jsonStr(path) + `,"find":"x","replace":"y","replace_all":true}`
	if res := decodeToolResult(t, s.runEditFileTool(context.Background(), call, &out)); !res.OK {
		t.Fatalf("replace_all must succeed: %+v", res)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "y y y" {
		t.Fatalf("content = %q", data)
	}
}

func TestFileEditRefusedInDryRun(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	s.cfg.DryRun = true
	path := filepath.Join(dir, "a.txt")

	call := llm.ToolCall{ID: "w1", Name: tools.NameWriteFile, Arguments: `{"path":` + jsonStr(path) + `,"content":"x"}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runWriteFileTool(context.Background(), call, &out))
	if res.OK {
		t.Fatalf("dry-run must refuse file edit: %+v", res)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("no file should be created in dry-run: %v", err)
	}
}

func TestFileEditOutsideRootRefused(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, _ := newFileEditSession(t, ap)
	// Path outside any allowed root (cwd, home, tmp): a drive/filesystem root.
	outside := filepath.Join(string(os.PathSeparator), "definitely-not-a-dmsh-root", "x.txt")
	call := llm.ToolCall{ID: "w1", Name: tools.NameWriteFile, Arguments: `{"path":` + jsonStr(outside) + `,"content":"x"}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runWriteFileTool(context.Background(), call, &out))
	if res.OK {
		t.Fatalf("outside-root write must fail: %+v", res)
	}
}

func TestFileEditDeclinedByUserLeavesFileUntouched(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: false}}
	s, dir := newFileEditSession(t, ap)
	path := filepath.Join(dir, "a.txt")
	os.WriteFile(path, []byte("orig"), 0o644)

	call := llm.ToolCall{ID: "e1", Name: tools.NameEditFile, Arguments: `{"path":` + jsonStr(path) + `,"find":"orig","replace":"changed"}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runEditFileTool(context.Background(), call, &out))
	if res.OK {
		t.Fatalf("declined edit must fail: %+v", res)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "orig" {
		t.Fatalf("file changed despite decline: %q", data)
	}
}

func TestApplyPatchToolAppliesUnifiedDiff(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	s.tools.Register(tools.ApplyPatchSpec(), func(context.Context, string) (string, error) { return "", nil })
	path := filepath.Join(dir, "a.txt")
	os.WriteFile(path, []byte("hello\nworld\n"), 0o644)

	patch := "@@ -1,2 +1,2 @@\n hello\n-world\n+Go\n"
	args, _ := json.Marshal(map[string]string{"path": path, "patch": patch})
	call := llm.ToolCall{ID: "p1", Name: tools.NameApplyPatch, Arguments: string(args)}
	var out strings.Builder
	res := decodeToolResult(t, s.runApplyPatchTool(context.Background(), call, &out))
	if !res.OK {
		t.Fatalf("apply_patch failed: %+v", res)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "hello\nGo\n" {
		t.Fatalf("content = %q", data)
	}
	if ap.req.Diff != patch {
		t.Fatalf("approval diff = %q, want patch", ap.req.Diff)
	}
	if _, err := s.undoLast(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "hello\nworld\n" {
		t.Fatalf("undo restored %q", data)
	}
}

func TestApplyPatchToolAppliesMultiFileDiff(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	s.tools.Register(tools.ApplyPatchSpec(), func(context.Context, string) (string, error) { return "", nil })
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	os.WriteFile(a, []byte("hello\nworld\n"), 0o644)
	os.WriteFile(b, []byte("foo\nbar\n"), 0o644)

	patch := "--- a/" + filepath.ToSlash(a) + "\n+++ b/" + filepath.ToSlash(a) + "\n@@ -1,2 +1,2 @@\n hello\n-world\n+Go\n" +
		"--- a/" + filepath.ToSlash(b) + "\n+++ b/" + filepath.ToSlash(b) + "\n@@ -1,2 +1,2 @@\n foo\n-bar\n+baz\n"
	args, _ := json.Marshal(map[string]string{"patch": patch})
	call := llm.ToolCall{ID: "p1", Name: tools.NameApplyPatch, Arguments: string(args)}
	var out strings.Builder
	res := decodeToolResult(t, s.runApplyPatchTool(context.Background(), call, &out))
	if !res.OK {
		t.Fatalf("multi-file apply_patch failed: %+v", res)
	}
	da, _ := os.ReadFile(a)
	db, _ := os.ReadFile(b)
	if string(da) != "hello\nGo\n" || string(db) != "foo\nbaz\n" {
		t.Fatalf("a=%q b=%q", da, db)
	}
}

func TestSlashUndoCallsUndoLast(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)
	path := filepath.Join(dir, "a.txt")
	os.WriteFile(path, []byte("orig"), 0o644)
	call := llm.ToolCall{ID: "e1", Name: tools.NameEditFile, Arguments: `{"path":` + jsonStr(path) + `,"find":"orig","replace":"x"}`}
	var out strings.Builder
	if res := decodeToolResult(t, s.runEditFileTool(context.Background(), call, &out)); !res.OK {
		t.Fatalf("edit: %+v", res)
	}
	m := newTestTui()
	m.s = s
	mm, _ := m.handleSlash("/undo")
	if !strings.Contains(mm.(tuiModel).content, "undone:") {
		t.Fatalf("slash /undo should report undone; content=%q", mm.(tuiModel).content)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "orig" {
		t.Fatalf("content after /undo = %q, want orig", data)
	}
}

func TestUndoRestoresEditAndRemovesCreatedFile(t *testing.T) {
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s, dir := newFileEditSession(t, ap)

	// edit an existing file
	existing := filepath.Join(dir, "existing.txt")
	os.WriteFile(existing, []byte("original"), 0o644)
	call := llm.ToolCall{ID: "e1", Name: tools.NameEditFile, Arguments: `{"path":` + jsonStr(existing) + `,"find":"original","replace":"edited"}`}
	var out strings.Builder
	if res := decodeToolResult(t, s.runEditFileTool(context.Background(), call, &out)); !res.OK {
		t.Fatalf("edit: %+v", res)
	}
	// create a new file
	created := filepath.Join(dir, "new.txt")
	call = llm.ToolCall{ID: "w1", Name: tools.NameWriteFile, Arguments: `{"path":` + jsonStr(created) + `,"content":"x"}`}
	if res := decodeToolResult(t, s.runWriteFileTool(context.Background(), call, &out)); !res.OK {
		t.Fatalf("write: %+v", res)
	}

	// undo create
	if _, err := s.undoLast(); err != nil {
		t.Fatalf("undo created: %v", err)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("created file should be removed by undo")
	}
	// undo edit
	if _, err := s.undoLast(); err != nil {
		t.Fatalf("undo edit: %v", err)
	}
	data, _ := os.ReadFile(existing)
	if string(data) != "original" {
		t.Fatalf("content = %q, want original", data)
	}
}
