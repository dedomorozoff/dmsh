// Package tools описывает инструменты (function calling), которые модель
// может вызвать вместо того, чтобы угадывать команду вслепую.
//
// Реализации read-only инструментов живут здесь же. Команды оболочки сюда
// не попадают намеренно: их исполнение обязано пройти через политику
// безопасности и подтверждение пользователя, поэтому run_command
// регистрируется слоем CLI.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/llm"
)

// Имена встроенных инструментов.
const (
	NameRunCommand = "run_command"
	NameReadFile   = "read_file"
	NameListDir    = "list_dir"
	NameSystemInfo = "system_info"
	NameTodo       = "todo"
	NameAsk        = "ask"
	NameWebSearch  = "websearch"
	NameWriteFile  = "write_file"
	NameEditFile   = "edit_file"
	NameApplyPatch = "apply_patch"
)

// Ограничения вывода: модель получает усечённый результат, иначе один
// гигантский листинг съест весь контекст.
const (
	MaxOutputBytes = 16 * 1024
	defaultMaxRead = 8 * 1024
	defaultList    = 200
)

// RunCommandArgs — аргументы run_command.
type RunCommandArgs struct {
	Command string `json:"command"`
	Reason  string `json:"reason,omitempty"`
}

// ReadFileArgs — аргументы read_file.
type ReadFileArgs struct {
	Path     string `json:"path"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// WriteFileArgs — аргументы write_file. Content пишется атомарно.
type WriteFileArgs struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

// EditFileArgs — аргументы edit_file: точное заменение Find на Replace.
type EditFileArgs struct {
	Path       string `json:"path"`
	Find       string `json:"find"`
	Replace    string `json:"replace"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

// ApplyPatchArgs — аргументы apply_patch: unified diff для одного файла.
type ApplyPatchArgs struct {
	Path  string `json:"path"`
	Patch string `json:"patch"`
}

// ListDirArgs — аргументы list_dir.
type ListDirArgs struct {
	Path  string `json:"path"`
	Limit int    `json:"limit,omitempty"`
}

// Result — результат вызова инструмента, который уходит модели.
type Result struct {
	OK       bool   `json:"ok"`
	Content  string `json:"content,omitempty"`
	Error    string `json:"error,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
}

// Runner исполняет один вызов инструмента и возвращает готовый текст для
// модели. Смысл ошибки должен быть в тексте: модель должна видеть, что
// пошло не так, и попробовать иначе.
type Runner func(ctx context.Context, rawArgs string) (string, error)

// Registry — набор инструментов, доступных модели в текущей сессии.
type Registry struct {
	order []string
	items map[string]entry
	roots []string
}

type entry struct {
	spec llm.ToolSpec
	run  Runner
}

// NewRegistry возвращает реестр с read-only инструментами. Команду
// оболочки добавляет вызывающая сторона через Register.
func NewRegistry() *Registry {
	r := &Registry{items: make(map[string]entry, 4)}
	r.Register(ReadFileSpec(), r.runReadFile)
	r.Register(ListDirSpec(), r.runListDir)
	r.Register(SystemInfoSpec(), runSystemInfo)
	return r
}

// Restrict ограничивает read_file и list_dir списком корневых каталогов.
// Если список пуст, ограничений нет. Метод возвращает реестр для цепочки.
func (r *Registry) Restrict(roots ...string) *Registry {
	r.roots = normalizeRoots(roots)
	return r
}

// DefaultRoots возвращает безопасные корни для файловых инструментов:
// рабочий каталог, домашний каталог пользователя и временный каталог.
func DefaultRoots() []string {
	var roots []string
	if cwd, err := os.Getwd(); err == nil {
		roots = append(roots, cwd)
	}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, home)
	}
	if tmp := os.TempDir(); tmp != "" {
		roots = append(roots, tmp)
	}
	return roots
}

func normalizeRoots(roots []string) []string {
	seen := make(map[string]bool, len(roots))
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		abs = filepath.Clean(abs)
		if resolved, err := resolvePath(abs); err == nil {
			abs = resolved
		}
		key := pathKey(abs)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, abs)
	}
	return out
}

// resolvePath раскрывает симлинки и короткие (8.3) имена Windows у пути,
// которого может ещё не быть: разрешается ближайший существующий родитель.
// Без этого write_file в новый файл не проходил проверку корней, когда
// %TEMP% на Windows приходит в коротком виде (RUNNER~1).
func resolvePath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path, nil
	}
	resolvedParent, err := resolvePath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(path)), nil
}

func pathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func (r *Registry) checkPath(path string) error {
	if len(r.roots) == 0 {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve path: %w", err)
	}
	abs = filepath.Clean(abs)
	resolved, err := resolvePath(abs)
	if err != nil {
		return fmt.Errorf("resolve path: %w", err)
	}
	abs = resolved
	for _, root := range r.roots {
		if withinRoot(abs, root) {
			return nil
		}
	}
	return fmt.Errorf("access to %s is outside the allowed roots", path)
}

func withinRoot(target, root string) bool {
	t, k := pathKey(target), pathKey(root)
	if t == k {
		return true
	}
	rel, err := filepath.Rel(k, t)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// CheckPath проверяет, что путь внутри разрешённых корней (если они заданы).
// Используется побочными инструментами вызывающей стороны.
func (r *Registry) CheckPath(path string) error { return r.checkPath(path) }

// Register добавляет или заменяет инструмент.
func (r *Registry) Register(spec llm.ToolSpec, run Runner) {
	name := strings.TrimSpace(spec.Name)
	if name == "" || run == nil {
		return
	}
	if spec.Type == "" {
		spec.Type = "function"
	}
	if _, ok := r.items[name]; !ok {
		r.order = append(r.order, name)
	}
	r.items[name] = entry{spec: spec, run: run}
}

// Specs возвращает схемы инструментов в порядке регистрации.
func (r *Registry) Specs() []llm.ToolSpec {
	out := make([]llm.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		if it, ok := r.items[name]; ok {
			out = append(out, it.spec)
		}
	}
	return out
}

// SpecsWithout возвращает схемы всех инструментов, кроме перечисленных.
// Нужен там, где набор инструментов зависит от режима: в help-режиме
// run_command не должен попадать в схемы вообще, иначе модель всё равно
// его видит и пытается звать.
func (r *Registry) SpecsWithout(skip ...string) []llm.ToolSpec {
	excluded := make(map[string]bool, len(skip))
	for _, name := range skip {
		excluded[name] = true
	}
	out := make([]llm.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		if excluded[name] {
			continue
		}
		if it, ok := r.items[name]; ok {
			out = append(out, it.spec)
		}
	}
	return out
}

// Has сообщает, что инструмент зарегистрирован.
func (r *Registry) Has(name string) bool {
	_, ok := r.items[name]
	return ok
}

// Unregister убирает инструмент: он перестаёт и вызываться, и показываться
// модели в списке схем.
func (r *Registry) Unregister(name string) {
	if _, ok := r.items[name]; !ok {
		return
	}
	delete(r.items, name)
	kept := r.order[:0]
	for _, n := range r.order {
		if n != name {
			kept = append(kept, n)
		}
	}
	r.order = kept
}

// Call выполняет инструмент. Ошибка не возвращается наружу, а упаковывается
// в JSON-результат: падение одного вызова не должно прерывать диалог.
func (r *Registry) Call(ctx context.Context, name, rawArgs string) string {
	it, ok := r.items[name]
	if !ok {
		return EncodeResult(Result{OK: false, Error: fmt.Sprintf("unknown tool %q", name)})
	}
	out, err := it.run(ctx, rawArgs)
	if err != nil {
		return EncodeResult(Result{OK: false, Error: err.Error()})
	}
	return out
}

// EncodeResult упаковывает результат в JSON с усечением вывода.
func EncodeResult(res Result) string {
	res.Content = Truncate(res.Content)
	data, err := json.Marshal(res)
	if err != nil {
		return fmt.Sprintf(`{"ok":false,"error":%q}`, err.Error())
	}
	return string(data)
}

// Truncate обрезает вывод, помечая обрезку, чтобы модель не приняла
// усечённые данные за полные.
func Truncate(s string) string {
	if len(s) <= MaxOutputBytes {
		return s
	}
	return s[:MaxOutputBytes] + "\n...[truncated]"
}

// ReadFileSpec — схема чтения текстового файла.
func ReadFileSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        NameReadFile,
		Description: "Read a UTF-8 text file from disk. Use it to inspect configs, logs and sources instead of guessing their content.",
		Parameters: objectSchema(map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path to the file to read.",
			},
			"max_bytes": map[string]any{
				"type":        "integer",
				"description": "Maximum number of bytes to return (default 8192).",
			},
		}, "path"),
	}
}

// WriteFileSpec — схема создания/перезаписи текстового файла. Регистрируется
// CLI: запись проходит через политику, подтверждение и аудит.
func WriteFileSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        NameWriteFile,
		Type:        "function",
		Description: "Create or overwrite a UTF-8 text file. The user sees a diff and can confirm; changes are reversible with undo.",
		Parameters: objectSchema(map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path of the file to create or overwrite, within an allowed root.",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "Full new file content.",
			},
			"overwrite": map[string]any{
				"type":        "boolean",
				"description": "Overwrite an existing file (default true). If false, fail when the file exists.",
			},
		}, "path", "content"),
	}
}

// EditFileSpec — схема точечной правки текстового файла. Регистрируется CLI.
func EditFileSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        NameEditFile,
		Type:        "function",
		Description: "Replace an exact occurrence of 'find' with 'replace' in a UTF-8 text file. Fails if 'find' is not found; set replace_all for every occurrence. The user sees a diff and can confirm; reversible with undo.",
		Parameters: objectSchema(map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path of the file to edit, within an allowed root.",
			},
			"find": map[string]any{
				"type":        "string",
				"description": "Exact text to find (must not be empty).",
			},
			"replace": map[string]any{
				"type":        "string",
				"description": "Replacement text (may be empty to delete).",
			},
			"replace_all": map[string]any{
				"type":        "boolean",
				"description": "Replace every occurrence instead of requiring exactly one.",
			},
		}, "path", "find", "replace"),
	}
}

// ApplyPatchSpec — схема применения unified diff. Регистрируется CLI.
func ApplyPatchSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        NameApplyPatch,
		Type:        "function",
		Description: "Apply a unified diff to a UTF-8 text file. Fails if the patch does not apply cleanly. The user sees the diff and can confirm; reversible with undo.",
		Parameters: objectSchema(map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path of the file to patch, within an allowed root.",
			},
			"patch": map[string]any{
				"type":        "string",
				"description": "Unified diff (one or more @@ hunks) for this file, or a multi-file diff with `--- a/file`/`+++ b/file` sections.",
			},
		}, "patch"),
	}
}

// ListDirSpec — схема листинга директории.
func ListDirSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        NameListDir,
		Description: "List directory entries with their size and modification time.",
		Parameters: objectSchema(map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Directory to list. Empty string means the current directory.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of entries to return (default 200).",
			},
		}),
	}
}

// SystemInfoSpec — схема сведений о системе.
func SystemInfoSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        NameSystemInfo,
		Description: "Report OS, architecture, CPU count, shell and working directory of the current session.",
		Parameters:  objectSchema(nil),
	}
}

// RunCommandSpec — схема запуска команды оболочки. Регистрируется CLI,
// потому что выполнение проходит через политику безопасности.
func RunCommandSpec(shell string) llm.ToolSpec {
	desc := "Run a single shell command and return its exit code, stdout and stderr."
	if shell != "" {
		desc = "Run a single shell command (" + shell + ") and return its exit code, stdout and stderr."
	}
	return llm.ToolSpec{
		Name:        NameRunCommand,
		Description: desc + " Prefer it over guessing when you need the real state of the system.",
		Parameters: objectSchema(map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Single-line command to execute.",
			},
			"reason": map[string]any{
				"type":        "string",
				"description": "Short explanation of why this command is needed.",
			},
		}, "command"),
	}
}

// AskArgs — аргументы инструмента ask.
type AskArgs struct {
	Question string   `json:"question"`
	Choices  []string `json:"choices,omitempty"`
}

// AskSpec — схема уточняющего вопроса пользователю. Регистрируется CLI:
// ответ читается из сессионного ввода, которого у инструментов нет.
func AskSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        NameAsk,
		Description: "Ask the user one focused question mid-task and wait for the answer. Use it only when the request is genuinely ambiguous; prefer a sensible default otherwise.",
		Parameters: objectSchema(map[string]any{
			"question": map[string]any{
				"type":        "string",
				"description": "The question to ask, in the user's language.",
			},
			"choices": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional short answers to offer the user.",
			},
		}, "question"),
	}
}

// WebSearchArgs — аргументы инструмента websearch.
type WebSearchArgs struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results,omitempty"`
}

// WebSearchSpec — схема веб-поиска. Результаты берёт провайдер инференса
// через свою search-модель, поэтому отдельных ключей не требуется.
func WebSearchSpec(searchModel string) llm.ToolSpec {
	desc := "Search the web and get a short list of results (title, url, snippet)."
	if searchModel != "" {
		desc += " Backed by the " + searchModel + " search model."
	}
	return llm.ToolSpec{
		Name:        NameWebSearch,
		Description: desc + " Use it for facts you cannot get from the local machine, such as release notes or current versions.",
		Parameters: objectSchema(map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Search query.",
			},
			"max_results": map[string]any{
				"type":        "integer",
				"description": "How many results to ask for (1-10, default 5).",
			},
		}, "query"),
	}
}

func objectSchema(props map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object"}
	if len(props) > 0 {
		schema["properties"] = props
	} else {
		schema["properties"] = map[string]any{}
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func (r *Registry) runReadFile(_ context.Context, rawArgs string) (string, error) {
	var args ReadFileArgs
	if err := json.Unmarshal([]byte(orEmptyObject(rawArgs)), &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	path := strings.TrimSpace(args.Path)
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	if err := r.checkPath(path); err != nil {
		return "", err
	}
	limit := args.MaxBytes
	if limit <= 0 || limit > MaxOutputBytes {
		limit = defaultMaxRead
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > limit {
		data = append(data[:limit], []byte("\n...[truncated]")...)
	}
	return EncodeResult(Result{OK: true, Content: string(data)}), nil
}

func (r *Registry) runListDir(_ context.Context, rawArgs string) (string, error) {
	var args ListDirArgs
	if err := json.Unmarshal([]byte(orEmptyObject(rawArgs)), &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	dir := strings.TrimSpace(args.Path)
	if dir == "" {
		dir = "."
	}
	if err := r.checkPath(dir); err != nil {
		return "", err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultList
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("list %s: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	var b strings.Builder
	for i, e := range entries {
		if i >= limit {
			fmt.Fprintf(&b, "...[%d more]\n", len(entries)-limit)
			break
		}
		info, err := e.Info()
		switch {
		case err != nil:
			b.WriteString(e.Name() + "\n")
		case e.IsDir():
			b.WriteString(e.Name() + "/\n")
		default:
			fmt.Fprintf(&b, "%s\t%d bytes\t%s\n", e.Name(), info.Size(), info.ModTime().Format("2006-01-02 15:04"))
		}
	}
	return EncodeResult(Result{OK: true, Content: b.String()}), nil
}

func runSystemInfo(_ context.Context, _ string) (string, error) {
	cwd, _ := os.Getwd()
	lines := []string{
		"os: " + runtime.GOOS + "/" + runtime.GOARCH,
		"cpu_cores: " + strconv.Itoa(runtime.NumCPU()),
		"cwd: " + cwd,
	}
	if runtime.GOOS == "windows" {
		lines = append(lines, "shell: powershell")
	} else if shell := os.Getenv("SHELL"); shell != "" {
		lines = append(lines, "shell: "+shell)
	}
	return EncodeResult(Result{OK: true, Content: strings.Join(lines, "\n")}), nil
}

func orEmptyObject(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "{}"
	}
	return raw
}
