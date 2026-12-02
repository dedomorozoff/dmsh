//go:build windows

package executor

import (
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// killTree должен гасить не только сам шелл: ping — отдельный процесс, он
// держит унаследованный пайп, и без убийства дерева Wait ждёт его конца.
func TestKillTreeStopsGrandchildren(t *testing.T) {
	cmd := exec.Command("cmd", "/c", "ping -n 30 127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	pid := uint32(cmd.Process.Pid)
	children := waitChildren(pid)
	if len(children) == 0 {
		t.Skip("cmd did not spawn a child process")
	}
	if err := killTree(pid); err != nil {
		t.Fatalf("killTree: %v", err)
	}
	_ = cmd.Wait()
	for _, child := range children {
		if processAlive(child) {
			t.Fatalf("child %d survived killTree", child)
		}
	}
}

func waitChildren(pid uint32) []uint32 {
	for i := 0; i < 100; i++ {
		if kids := childProcesses()[pid]; len(kids) > 0 {
			return kids
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

func processAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	event, err := windows.WaitForSingleObject(h, 200)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}
