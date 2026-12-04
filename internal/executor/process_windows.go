//go:build windows

package executor

import (
	"errors"
	"os"
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// boundCommand гасит дерево процессов: потомок cmd или powershell держит
// унаследованный пайп, и Wait не дождётся EOF. Дерево снимается через
// Toolhelp, а не taskkill.exe, который на холодной машине стоит секунды.
func boundCommand(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return killTree(uint32(cmd.Process.Pid))
	}
	cmd.WaitDelay = waitDelay
}

// treeKillDeadline — сколько ждём фактической смерти дерева. TerminateProcess
// только помечает процесс завершённым: на загруженной машине потомок ещё
// сотни миллисекунд отвечает на OpenProcess, и «дерево убито» было бы
// неправдой — вызывающий код сразу закрывает пайпы и ждёт Wait.
const treeKillDeadline = 2 * time.Second

// killTree завершает процесс и его потомков, начиная с листьев, и возвращается,
// когда дерево действительно мертво (или истёк срок): TerminateProcess только
// помечает процесс, а вызывающий код сразу закрывает пайпы и ждёт Wait.
// Процессы, появившиеся после снимка, уже не важны — как и раньше.
func killTree(pid uint32) error {
	order := descendants(pid)
	procs := make(map[uint32]windows.Filetime, len(order))
	for _, p := range order {
		procs[p] = processStart(p)
	}
	var rootErr error
	for _, p := range order {
		if err := terminateProcess(p); p == pid {
			rootErr = err
		}
	}
	for deadline := time.Now().Add(treeKillDeadline); anyAlive(procs) && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if errors.Is(rootErr, windows.ERROR_INVALID_PARAMETER) {
		return os.ErrProcessDone
	}
	return rootErr
}

// descendants возвращает pid со всеми потомками, листья первыми.
func descendants(pid uint32) []uint32 {
	children := childProcesses()
	order := make([]uint32, 0, 8)
	seen := make(map[uint32]bool, 8)
	var walk func(uint32)
	walk = func(p uint32) {
		if seen[p] {
			return
		}
		seen[p] = true
		for _, child := range children[p] {
			walk(child)
		}
		order = append(order, p)
	}
	walk(pid)
	return order
}

// anyAlive сообщает, что кто-то из процессов ещё не завершился.
func anyAlive(procs map[uint32]windows.Filetime) bool {
	for pid, start := range procs {
		if sameProcess(pid, start) {
			return true
		}
	}
	return false
}

// sameProcess сообщает, что pid всё ещё принадлежит тому же процессу и тот жив.
// Переиспользованный pid — уже другой процесс: он не считается ни живым
// потомком, ни поводом его завершать.
func sameProcess(pid uint32, start windows.Filetime) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	if start != (windows.Filetime{}) {
		if got := startTime(h); got != (windows.Filetime{}) && got != start {
			return false
		}
	}
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

// processStart читает время создания процесса; ноль означает «не прочитать».
func processStart(pid uint32) windows.Filetime {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return windows.Filetime{}
	}
	defer windows.CloseHandle(h)
	return startTime(h)
}

func startTime(h windows.Handle) windows.Filetime {
	var start windows.Filetime
	if err := windows.GetProcessTimes(h, &start, new(windows.Filetime), new(windows.Filetime), new(windows.Filetime)); err != nil {
		return windows.Filetime{}
	}
	return start
}

// childProcesses собирает карту «родитель → дети» одним снимком; процессы,
// появившиеся после снимка, уже не важны.
func childProcesses() map[uint32][]uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	children := make(map[uint32][]uint32, 64)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
	}
	return children
}

func terminateProcess(pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

// Stop terminates a started process and its descendants. Long-lived children
// (MCP servers, pty hosts) need the same tree kill as a timed-out command:
// killing only the parent leaves a child holding the inherited pipes.
func Stop(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	err := killTree(uint32(cmd.Process.Pid))
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
