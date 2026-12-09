//go:build windows

package onboard

import (
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// killTree stops the AWS CLI and the session-manager-plugin it started;
// killing aws.exe alone would leave the plugin holding the port.
func killTree(cmd *exec.Cmd) {
	k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	k.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if k.Run() != nil {
		_ = cmd.Process.Kill()
	}
}

// jobHandle is a job object that kills its processes when Kurix exits,
// even if Kurix is killed, so no session-manager-plugin.exe is orphaned.
type jobHandle struct{ h windows.Handle }

func (j jobHandle) close() {
	if j.h != 0 {
		_ = windows.CloseHandle(j.h)
	}
}

// bindToParent puts the AWS CLI (and the plugin it starts, which inherits
// the job) in a kill-on-close job. Best effort: on failure the tunnel
// still works, it just is not tied to Kurix's lifetime.
func bindToParent(cmd *exec.Cmd) jobHandle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return jobHandle{}
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return jobHandle{}
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return jobHandle{}
	}
	defer windows.CloseHandle(p)
	if err := windows.AssignProcessToJobObject(job, p); err != nil {
		_ = windows.CloseHandle(job)
		return jobHandle{}
	}
	return jobHandle{job}
}
