//go:build windows

package executor

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
)

// boundCommand гасит дерево процессов: taskkill /T убивает и потомков cmd
// или powershell, иначе они держат унаследованный пайп и Wait не видит EOF.
func boundCommand(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		pid := strconv.Itoa(cmd.Process.Pid)
		if err := exec.Command("taskkill", "/T", "/F", "/PID", pid).Run(); err == nil {
			return nil
		}
		if err := cmd.Process.Kill(); err != nil {
			if errors.Is(err, os.ErrProcessDone) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	cmd.WaitDelay = waitDelay
}
