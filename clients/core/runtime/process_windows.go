//go:build windows

package runtime

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

// createNewProcessGroup lets us send the kernel a CTRL_BREAK_EVENT so it can
// release TUN devices before being killed. It is CREATE_NEW_PROCESS_GROUP.
const createNewProcessGroup = 0x00000200

// ctrlBreakEvent is CTRL_BREAK_EVENT.
const ctrlBreakEvent = 1

// prepareCommand hides the console window for background proxy kernels on
// Windows and puts each kernel into its own process group so a graceful
// CTRL_BREAK_EVENT can be delivered on Stop.
func prepareCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup,
	}
}

// terminateProcess force-kills on Windows (no SIGTERM support).
func terminateProcess(p *os.Process) error {
	return p.Kill()
}

// terminateGracefully prefers a gentle CTRL_BREAK_EVENT (which lets
// sing-box/mihomo clean up TUN adapters and routes), falling back to a hard
// kill when the event cannot be delivered (e.g. the child ignored it or no
// console is attached).
func terminateGracefully(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := generateConsoleCtrlEvent(ctrlBreakEvent, uint32(cmd.Process.Pid)); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}

// --- Job Object: kill the kernel tree when the client dies ---

const (
	// JobObjectExtendedLimitInformation is the JobObjectInformationClass
	// accepted by SetInformationJobObject for the extended limits struct.
	JobObjectExtendedLimitInformation = 9

	// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE: when the last handle to the job
	// closes (which happens when this process dies for any reason, including
	// a hard kill from Task Manager), Windows terminates every process still
	// assigned to the job.
	JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE = 0x00002000

	// Access rights required by AssignProcessToJobObject.
	processSetQuota    = 0x0100
	processTerminate   = 0x0001
	processJobAccess   = processSetQuota | processTerminate // 0x0101
	jobObjectNoneFlags = 0
)

// jobObjectBasicLimitInformation mirrors JOBOBJECT_BASIC_LIMIT_INFORMATION.
// The explicit padding fields keep the amd64 layout exact (64 bytes):
// LARGE_INTEGER(8) *2, DWORD(4)+pad(4), SIZE_T(8)*2, DWORD(4)+pad(4),
// ULONG_PTR(8), DWORD(4), DWORD(4).
type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	_                       uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	_                       uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

// ioCounters mirrors IO_COUNTERS (48 bytes on amd64).
type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

// jobObjectExtendedLimitInformation mirrors
// JOBOBJECT_EXTENDED_LIMIT_INFORMATION (112 bytes of documented fields).
// The trailing reserved words pad the Go struct out to 144 bytes, which is
// what the Win32 headers hand the kernel on 64-bit Windows once the struct
// is rounded up; keeping the same footprint avoids any size mismatch on
// SetInformationJobObject.
type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation // 64 bytes
	IoInfo                ioCounters                     // 48 bytes
	reserved              [4]uintptr                     // 32 bytes -> 144 total
}

// Compile-time layout assertions: a wrong size here would silently disable
// the kill-on-close guarantee, so fail the build instead.
var (
	_ [unsafe.Sizeof(jobObjectBasicLimitInformation{}) - 64]byte
	_ [64 - unsafe.Sizeof(jobObjectBasicLimitInformation{})]byte
	_ [unsafe.Sizeof(ioCounters{}) - 48]byte
	_ [48 - unsafe.Sizeof(ioCounters{})]byte
	_ [unsafe.Sizeof(jobObjectExtendedLimitInformation{}) - 144]byte
	_ [144 - unsafe.Sizeof(jobObjectExtendedLimitInformation{})]byte
)

var (
	modkernel32 = syscall.NewLazyDLL("kernel32.dll")

	procCreateJobObjectW          = modkernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject   = modkernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject  = modkernel32.NewProc("AssignProcessToJobObject")
	procOpenProcess               = modkernel32.NewProc("OpenProcess")
	procGenerateConsoleCtrlEvent  = modkernel32.NewProc("GenerateConsoleCtrlEvent")
)

var (
	jobOnce   sync.Once
	jobHandle syscall.Handle // 0 when the job could not be created
)

// generateConsoleCtrlEvent delivers evt (CTRL_BREAK_EVENT) to the process
// group identified by pid. It returns nil on success.
func generateConsoleCtrlEvent(evt, pid uint32) error {
	r, _, callErr := procGenerateConsoleCtrlEvent.Call(uintptr(evt), uintptr(pid))
	if r == 0 {
		return callErr
	}
	return nil
}

// kernelJobObject lazily creates the process-wide Job Object and configures
// it to kill every assigned process once the last handle closes (i.e. when
// this process exits, crashes or is force-killed). The handle is deliberately
// kept open for the lifetime of the process: closing it would kill the
// kernels, and the OS closes it on our behalf when we die.
func kernelJobObject() syscall.Handle {
	jobOnce.Do(func() {
		h, _, _ := procCreateJobObjectW.Call(0, 0)
		if h == 0 {
			return
		}
		var info jobObjectExtendedLimitInformation
		info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		r, _, _ := procSetInformationJobObject.Call(
			h,
			uintptr(JobObjectExtendedLimitInformation),
			uintptr(unsafe.Pointer(&info)),
			unsafe.Sizeof(info),
		)
		if r == 0 {
			// Without the limit flag the job is useless: drop the handle
			// rather than leaking an unconfigured job.
			_ = syscall.CloseHandle(syscall.Handle(h))
			return
		}
		jobHandle = syscall.Handle(h)
	})
	return jobHandle
}

// afterStart assigns a freshly started kernel process to the kill-on-close
// Job Object. Any failure is ignored: losing the guarantee must never stop
// the kernel from running.
func afterStart(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	job := kernelJobObject()
	if job == 0 {
		return
	}
	proc, _, _ := procOpenProcess.Call(
		uintptr(processJobAccess),
		0,
		uintptr(uint32(cmd.Process.Pid)),
	)
	if proc == 0 {
		return
	}
	defer func() { _ = syscall.CloseHandle(syscall.Handle(proc)) }()
	_, _, _ = procAssignProcessToJobObject.Call(uintptr(job), proc)
}
