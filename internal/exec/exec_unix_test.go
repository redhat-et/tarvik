//go:build unix

package exec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestExecToolTimeoutStopsChildren checks commands whose children keep the
// output open after the shell is gone. Execute must return, and the children
// must not keep running.
func TestExecToolTimeoutStopsChildren(t *testing.T) {
	tests := []struct {
		name    string
		command string
	}{
		{"shell waits for its child", "sleep 30 & echo $! >%s; wait"},
		{"shell exits before its child", "sleep 30 & echo $! >%s"},
		{"shell fails before its child", "sleep 30 & echo $! >%s; exit 1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "pid")
			command := strings.Replace(tt.command, "%s", pidFile, 1)
			tool := NewExecTool(ExecConfig{Timeout: 1, MaxOutput: 1000})

			start := time.Now()
			result := tool.Execute(context.Background(),
				map[string]any{"command": command})
			elapsed := time.Since(start)

			if elapsed > 10*time.Second {
				t.Errorf("Execute returned after %s, want about 1s", elapsed)
			}
			if !result.Error || !strings.Contains(result.Output, "timed out") {
				t.Errorf("expected a timeout error, got error=%v output=%q",
					result.Error, result.Output)
			}
			if pid := readPID(t, pidFile); !exitsWithin(pid, 2*time.Second) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Errorf("child process %d is still running", pid)
			}
		})
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func exitsWithin(pid int, limit time.Duration) bool {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
	}
	return false
}
