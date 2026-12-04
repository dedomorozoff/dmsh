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
//
// Потомок опознаётся парой «pid + время создания»: под `go test ./...` соседние
// пакеты непрерывно рождают процессы, и голый pid после убийства достаётся
// чужому процессу — проверка принимала его за выжившего потомка.
func TestKillTreeStopsGrandchildren(t *testing.T) {
	cmd := exec.Command("cmd", "/c", "ping -n 30 127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	children := waitChildren(uint32(cmd.Process.Pid))
	if len(children) == 0 {
		t.Skip("cmd did not spawn a child process")
	}
	if err := killTree(uint32(cmd.Process.Pid)); err != nil {
		t.Fatalf("killTree: %v", err)
	}
	_ = cmd.Wait()
	for _, child := range children {
		if sameProcess(child.pid, child.start) {
			t.Fatalf("child %d survived killTree", child.pid)
		}
	}
}

// procRef — процесс, каким он был в момент снимка.
type procRef struct {
	pid   uint32
	start windows.Filetime
}

func waitChildren(pid uint32) []procRef {
	for i := 0; i < 100; i++ {
		if kids := childProcesses()[pid]; len(kids) > 0 {
			refs := make([]procRef, 0, len(kids))
			for _, kid := range kids {
				refs = append(refs, procRef{pid: kid, start: processStart(kid)})
			}
			return refs
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}
