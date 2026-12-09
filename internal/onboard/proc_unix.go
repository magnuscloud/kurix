//go:build !windows

package onboard

import (
	"os/exec"
	"syscall"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func hideWindow(*exec.Cmd) {}

// killTree stops the AWS CLI and the session-manager-plugin it started.
func killTree(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// jobHandle is a Windows job object; on Unix the process group does the job.
type jobHandle struct{}

func (jobHandle) close() {}

func bindToParent(*exec.Cmd) jobHandle { return jobHandle{} }
