package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"
	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/executor"
	"github.com/dedomorozoff/dmsh/internal/fsutil"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/policy"
	"github.com/dedomorozoff/dmsh/internal/prompt"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

// maxUndoStack ограничивает число откатов в памяти сессии.
const maxUndoStack = 50

type undoEntry struct {
	Path     string
	Original []byte
	Created  bool
}

// writeFileArgs is parsed locally to distinguish absent `overwrite` (default
// true) from an explicit false.
type writeFileArgs struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite *bool  `json:"overwrite"`
}

func (s *session) fileEditAllowed() error {
	if s.cfg.Mode == config.ModeHelp {
		return errors.New("file editing is disabled in help mode: explain the change instead")
	}
	if s.cfg.DryRun {
		return errors.New("dry-run is enabled: file edits are not applied; answer with the change instead")
	}
	return nil
}

func (s *session) pushUndo(e undoEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.undoStack = append(s.undoStack, e)
	if len(s.undoStack) > maxUndoStack {
		s.undoStack = s.undoStack[len(s.undoStack)-maxUndoStack:]
	}
}

// undoLast отменяет последнее изменение файлового инструмента.
func (s *session) undoLast() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.undoStack) == 0 {
		return "", errors.New("nothing to undo")
	}
	e := s.undoStack[len(s.undoStack)-1]
	s.undoStack = s.undoStack[:len(s.undoStack)-1]
	if e.Created {
		if err := os.Remove(e.Path); err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return e.Path, nil
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(e.Path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := fsutil.WriteAtomic(e.Path, e.Original, mode); err != nil {
		return "", err
	}
	return e.Path, nil
}

func (s *session) resolveEditPath(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "" {
		return "", errors.New("path is required")
	}
	abs, err := filepath.Abs(expandHome(path))
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	abs = filepath.Clean(abs)
	if s.tools != nil {
		if err := s.tools.CheckPath(abs); err != nil {
			return "", err
		}
	}
	if isInsideGitDir(abs) {
		return "", fmt.Errorf("refusing to modify path inside .git: %s", path)
	}
	if info, err := os.Lstat(abs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing to modify a symlink: %s", path)
	}
	return abs, nil
}

func isInsideGitDir(abs string) bool {
	slash := filepath.ToSlash(abs)
	return strings.Contains(slash, "/.git/") || strings.HasSuffix(slash, "/.git")
}

func fileDisplay(cwd, abs string) string {
	if rel, err := filepath.Rel(cwd, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return abs
}

func makeDiff(abs, original, newContent string) string {
	label := filepath.Base(abs)
	return udiff.Unified("a/"+label, "b/"+label, original, newContent)
}

func (s *session) approveFilePatch(ctx context.Context, display, diff string, out io.Writer) error {
	if s.autoYes {
		return nil
	}
	if s.approver != nil {
		ans := s.approver.Approve(ctx, approvalRequest{
			Kind: approvalFilePatch, Text: display, Risk: prompt.RiskMedium,
			Reason: "file edit", Diff: diff,
		})
		if ans.Err != nil {
			return ans.Err
		}
		if !ans.OK {
			return errors.New("user declined the file change")
		}
		return nil
	}
	if s.input != nil {
		ok, err := s.confirmOK(out, "apply file change?")
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("user declined the file change")
		}
		return nil
	}
	return errors.New("file edit confirmation is required but no dialog is available; not applied")
}

func (s *session) filePatchDecision(allowed bool, reason string) policy.Decision {
	return policy.Decision{Allowed: allowed, Risk: prompt.RiskMedium, Reason: reason}
}

func (s *session) runWriteFileTool(ctx context.Context, call llm.ToolCall, out io.Writer) string {
	var args writeFileArgs
	if err := json.Unmarshal([]byte(orEmptyToolArgs(call.Arguments)), &args); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "invalid arguments: " + err.Error()})
	}
	abs, err := s.resolveEditPath(args.Path)
	if err != nil {
		s.audit(args.Path, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}
	if err := s.fileEditAllowed(); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	overwrite := true
	if args.Overwrite != nil {
		overwrite = *args.Overwrite
	}
	existing, readErr := os.ReadFile(abs)
	exists := readErr == nil
	if exists && !overwrite {
		return tools.EncodeResult(tools.Result{OK: false, Error: "file already exists: " + abs})
	}

	original := ""
	if exists {
		original = string(existing)
	}
	cwd, _ := os.Getwd()
	display := fileDisplay(cwd, abs)
	diff := makeDiff(abs, original, args.Content)
	if err := s.approveFilePatch(ctx, display, diff, out); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	mode := os.FileMode(0o644)
	if info, err := os.Stat(abs); err == nil {
		mode = info.Mode().Perm()
	}
	if err := fsutil.WriteAtomic(abs, []byte(args.Content), mode); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: "write " + abs + ": " + err.Error()})
	}
	s.pushUndo(undoEntry{Path: abs, Original: append([]byte(nil), existing...), Created: !exists})
	s.audit(abs, "tool", s.filePatchDecision(true, "write_file"), executor.Result{})
	return tools.EncodeResult(tools.Result{OK: true, Content: "wrote " + display})
}

func (s *session) runEditFileTool(ctx context.Context, call llm.ToolCall, out io.Writer) string {
	var args tools.EditFileArgs
	if err := json.Unmarshal([]byte(orEmptyToolArgs(call.Arguments)), &args); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "invalid arguments: " + err.Error()})
	}
	abs, err := s.resolveEditPath(args.Path)
	if err != nil {
		s.audit(args.Path, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}
	if err := s.fileEditAllowed(); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}
	if args.Find == "" {
		return tools.EncodeResult(tools.Result{OK: false, Error: "find must not be empty"})
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "read " + abs + ": " + err.Error()})
	}
	original := string(data)
	count := strings.Count(original, args.Find)
	if count == 0 {
		return tools.EncodeResult(tools.Result{OK: false, Error: "find text not found in " + abs})
	}
	if count > 1 && !args.ReplaceAll {
		return tools.EncodeResult(tools.Result{OK: false, Error: fmt.Sprintf("find text occurs %d times; set replace_all to replace every occurrence", count)})
	}
	newContent := strings.ReplaceAll(original, args.Find, args.Replace)
	if !args.ReplaceAll {
		newContent = strings.Replace(original, args.Find, args.Replace, 1)
	}

	cwd, _ := os.Getwd()
	display := fileDisplay(cwd, abs)
	diff := makeDiff(abs, original, newContent)
	if err := s.approveFilePatch(ctx, display, diff, out); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	mode := os.FileMode(0o644)
	if info, err := os.Stat(abs); err == nil {
		mode = info.Mode().Perm()
	}
	if err := fsutil.WriteAtomic(abs, []byte(newContent), mode); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: "write " + abs + ": " + err.Error()})
	}
	s.pushUndo(undoEntry{Path: abs, Original: append([]byte(nil), data...), Created: false})
	s.audit(abs, "tool", s.filePatchDecision(true, "edit_file"), executor.Result{})
	return tools.EncodeResult(tools.Result{OK: true, Content: "edited " + display})
}

func (s *session) runApplyPatchTool(ctx context.Context, call llm.ToolCall, out io.Writer) string {
	var args tools.ApplyPatchArgs
	if err := json.Unmarshal([]byte(orEmptyToolArgs(call.Arguments)), &args); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "invalid arguments: " + err.Error()})
	}
	if strings.TrimSpace(args.Patch) == "" {
		return tools.EncodeResult(tools.Result{OK: false, Error: "patch must not be empty"})
	}
	// Multi-file unified diff: no explicit `path`, sections name their files.
	if strings.TrimSpace(args.Path) == "" {
		return s.applyMultiFilePatch(ctx, args.Patch, out)
	}
	abs, err := s.resolveEditPath(args.Path)
	if err != nil {
		s.audit(args.Path, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}
	if err := s.fileEditAllowed(); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "read " + abs + ": " + err.Error()})
	}
	original := string(data)
	newContent, err := applyUnifiedPatch(original, args.Patch)
	if err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "patch does not apply: " + err.Error()})
	}

	cwd, _ := os.Getwd()
	display := fileDisplay(cwd, abs)
	if err := s.approveFilePatch(ctx, display, args.Patch, out); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	mode := os.FileMode(0o644)
	if info, err := os.Stat(abs); err == nil {
		mode = info.Mode().Perm()
	}
	if err := fsutil.WriteAtomic(abs, []byte(newContent), mode); err != nil {
		s.audit(abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
		return tools.EncodeResult(tools.Result{OK: false, Error: "write " + abs + ": " + err.Error()})
	}
	s.pushUndo(undoEntry{Path: abs, Original: append([]byte(nil), data...), Created: false})
	s.audit(abs, "tool", s.filePatchDecision(true, "apply_patch"), executor.Result{})
	return tools.EncodeResult(tools.Result{OK: true, Content: "patched " + display})
}

type pendingFilePatch struct {
	abs        string
	display    string
	original   []byte
	newContent string
	mode       os.FileMode
}

// applyMultiFilePatch применяет multi-file unified diff. Сначала проверяет
// все файлы (sandbox + что патч применяется), и только потом пишет, чтобы
// не оставить половину изменённой.
func (s *session) applyMultiFilePatch(ctx context.Context, patch string, out io.Writer) string {
	if err := s.fileEditAllowed(); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}
	sections := splitFilePatches(patch)
	if len(sections) == 0 {
		return tools.EncodeResult(tools.Result{OK: false, Error: "no file sections in patch; include `--- a/file` and `+++ b/file` headers"})
	}
	cwd, _ := os.Getwd()
	pending := make([]pendingFilePatch, 0, len(sections))
	for _, sec := range sections {
		if strings.TrimSpace(sec.Path) == "" {
			return tools.EncodeResult(tools.Result{OK: false, Error: "file section has no target path"})
		}
		abs, err := s.resolveEditPath(sec.Path)
		if err != nil {
			s.audit(sec.Path, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
			return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return tools.EncodeResult(tools.Result{OK: false, Error: "read " + abs + ": " + err.Error()})
		}
		newContent, err := applyUnifiedPatch(string(data), sec.Patch)
		if err != nil {
			return tools.EncodeResult(tools.Result{OK: false, Error: "patch does not apply to " + sec.Path + ": " + err.Error()})
		}
		mode := os.FileMode(0o644)
		if info, err := os.Stat(abs); err == nil {
			mode = info.Mode().Perm()
		}
		pending = append(pending, pendingFilePatch{
			abs: abs, display: fileDisplay(cwd, abs), original: append([]byte(nil), data...), newContent: newContent, mode: mode,
		})
	}

	label := fmt.Sprintf("%d files", len(pending))
	if len(pending) == 1 {
		label = pending[0].display
	}
	if err := s.approveFilePatch(ctx, label, patch, out); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}
	for _, p := range pending {
		if err := fsutil.WriteAtomic(p.abs, []byte(p.newContent), p.mode); err != nil {
			s.audit(p.abs, "tool", s.filePatchDecision(false, err.Error()), executor.Result{})
			return tools.EncodeResult(tools.Result{OK: false, Error: "write " + p.abs + ": " + err.Error()})
		}
		s.pushUndo(undoEntry{Path: p.abs, Original: append([]byte(nil), p.original...), Created: false})
		s.audit(p.abs, "tool", s.filePatchDecision(true, "apply_patch"), executor.Result{})
	}
	return tools.EncodeResult(tools.Result{OK: true, Content: "patched " + label})
}

func orEmptyToolArgs(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "{}"
	}
	return raw
}
