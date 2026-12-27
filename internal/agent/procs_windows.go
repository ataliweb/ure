//go:build windows

package agent

import (
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

// startGrouped starts cmd in a job object. kill ends every process still in it, so that nothing the
// agent left running can change files after they were inspected.
func startGrouped(cmd *exec.Cmd, interactive bool) (kill func(), err error) {
	job, jerr := windows.CreateJobObject(nil, nil)
	if err := cmd.Start(); err != nil {
		if jerr == nil {
			_ = windows.CloseHandle(job)
		}
		return nil, err
	}
	if jerr != nil {
		return func() {}, nil
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, _ = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
		_ = windows.AssignProcessToJobObject(job, h)
		_ = windows.CloseHandle(h)
	}
	return func() {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
	}, nil
}
