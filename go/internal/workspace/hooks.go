package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// ErrHookTimeout marks a hook that exceeded hooks.timeout_ms.
var ErrHookTimeout = errors.New("hook_timeout")

// maxLoggedHookOutput bounds how much hook output is kept for logging
// (SPEC section 15.4: hook output SHOULD be truncated in logs).
const maxLoggedHookOutput = 4096

// runScript runs a workspace hook script via `bash -lc <script>` with dir as the
// working directory and a hard timeout (SPEC section 9.4). It returns the
// captured (combined) output truncated for logging, and an error on non-zero
// exit or timeout.
//
// The script runs in its own process group so that on timeout the entire group
// (including any background children the hook spawned) is killed, not just the
// top-level shell.
func runScript(script, dir string, timeout time.Duration) (string, error) {
	cmd := exec.Command("bash", "-lc", script)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	if err := cmd.Start(); err != nil {
		return "", err
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-timer.C:
		killGroup(cmd)
		<-done // reap the shell and ensure all output writes have stopped
		return truncate(buf.String(), maxLoggedHookOutput), fmt.Errorf("%w after %s", ErrHookTimeout, timeout)
	case err := <-done:
		logged := truncate(buf.String(), maxLoggedHookOutput)
		if err != nil {
			return logged, err
		}
		return logged, nil
	}
}

// killGroup sends SIGKILL to the script's whole process group. With Setpgid the
// shell is the group leader, so its PID equals the process-group ID and the
// negative-PID kill reaches every descendant in the group.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated)"
}
