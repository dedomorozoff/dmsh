//go:build windows

package executor

import (
	"errors"
	"os"
	"os/exec"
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

// killTree завершает процесс и его потомков, начиная с листьев.
func killTree(pid uint32) error {
	children := childProcesses()
	var rootErr error
	var walk func(uint32)
	walk = func(p uint32) {
		for _, child := range children[p] {
			walk(child)
		}
		if err := terminateProcess(p); p == pid {
			rootErr = err
		}
	}
	walk(pid)
	if errors.Is(rootErr, windows.ERROR_INVALID_PARAMETER) {
		return os.ErrProcessDone
	}
	return rootErr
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
