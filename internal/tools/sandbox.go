// Sandbox for the file tools: allowed roots, credential trees and device
// paths. Kept apart from the tool schemas so the rules are easy to audit.
package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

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
	// Devices and DOS device names are refused even without roots: no root
	// makes them a regular file, and opening one may block forever.
	if reason := specialPathReason(path); reason != "" {
		return fmt.Errorf("access to %s is blocked: %s", path, reason)
	}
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
	// A symlink may lead to a device while its own name looks ordinary.
	if reason := specialPathReason(abs); reason != "" {
		return fmt.Errorf("access to %s is blocked: %s", path, reason)
	}
	for _, root := range r.roots {
		if withinRoot(abs, root) {
			return checkInsideRoot(abs, path)
		}
	}
	return fmt.Errorf("access to %s is outside the allowed roots", path)
}

// sensitivePaths are credential stores refused inside allowed roots, matched
// as whole path components. Home and .config itself stay readable.
var sensitivePaths = [][]string{
	{".ssh"},
	{".aws"},
	{".gnupg"},
	{".kube"},
	{".docker"},
	{".azure"},
	{".password-store"},
	{".netrc"},
	{".git-credentials"},
	{".npmrc"},
	{".pypirc"},
	{".vault-token"},
	{".config", "gh"},
	{".config", "gcloud"},
	{".local", "share", "keyrings"},
}

// checkInsideRoot refuses credential stores and non-regular files (devices,
// sockets, FIFOs) anywhere under an allowed root.
func checkInsideRoot(abs, display string) error {
	if name := sensitiveMatch(abs); name != "" {
		return fmt.Errorf("access to %s is blocked: sensitive directory %s", display, name)
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() || info.Mode().IsRegular() {
		return nil
	}
	return fmt.Errorf("access to %s is blocked: not a regular file (%s)", display, fileKind(info.Mode()))
}

func sensitiveMatch(path string) string {
	parts := pathComponents(path)
	for _, rule := range sensitivePaths {
		for i := 0; i+len(rule) <= len(parts); i++ {
			match := true
			for j, want := range rule {
				if !segmentEqual(parts[i+j], want) {
					match = false
					break
				}
			}
			if match {
				return strings.Join(rule, "/")
			}
		}
	}
	return ""
}

// specialPathReason names why a path can never be a sandboxed file: the
// Windows device namespace, /dev, or a reserved DOS device name.
func specialPathReason(path string) string {
	slash := strings.ReplaceAll(path, `\`, "/")
	if slash == "//." || slash == "//?" || strings.HasPrefix(slash, "//./") || strings.HasPrefix(slash, "//?/") {
		return "Windows device path"
	}
	if slash == "/dev" || strings.HasPrefix(slash, "/dev/") {
		return "device path under /dev"
	}
	for _, seg := range pathComponents(path) {
		if name := dosDeviceName(seg); name != "" {
			return "reserved device name " + name
		}
	}
	return ""
}

func pathComponents(path string) []string {
	return strings.FieldsFunc(strings.ReplaceAll(path, `\`, "/"), func(r rune) bool { return r == '/' })
}

// dosDeviceName reports a reserved DOS name, ignoring case everywhere. On
// Windows the name before the first dot counts (CON.txt) and a trailing
// colon is dropped (NUL:).
func dosDeviceName(seg string) string {
	if runtime.GOOS == "windows" {
		seg = strings.TrimRight(seg, ". ")
		if i := strings.IndexByte(seg, '.'); i >= 0 {
			seg = strings.TrimRight(seg[:i], " ")
		}
		seg = strings.TrimSuffix(seg, ":")
	}
	upper := strings.ToUpper(seg)
	switch upper {
	case "CON", "NUL", "PRN", "AUX":
		return upper
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) && upper[3] >= '1' && upper[3] <= '9' {
		return upper
	}
	return ""
}

func segmentEqual(got, want string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(got, want)
	}
	return got == want
}

func fileKind(m os.FileMode) string {
	switch {
	case m&os.ModeSocket != 0:
		return "socket"
	case m&os.ModeNamedPipe != 0:
		return "named pipe"
	case m&os.ModeDevice != 0:
		return "device"
	case m&os.ModeIrregular != 0:
		return "irregular file"
	}
	return "special file"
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
