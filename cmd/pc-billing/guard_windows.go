//go:build windows

package main

import (
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// runGuard keeps the agent alive. Only one guard runs per config file.
func runGuard(exe, cfgPath string) {
	runtime.LockOSThread() // Windows ties the mutex to this thread
	h := fnv.New64a()
	h.Write([]byte(cfgPath))
	name, _ := syscall.UTF16PtrFromString(fmt.Sprintf(`Local\PCBillingGuard-%x`, h.Sum64()))
	mutex, _, _ := modKernel32.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(name)))
	if mutex != 0 {
		// After an update the old guard needs a moment to leave.
		const waitTimeout = 0x102
		if r, _, _ := modKernel32.NewProc("WaitForSingleObject").Call(mutex, 5000); r == waitTimeout {
			return
		}
	}
	_ = os.Remove(exe + ".old")

	supervise(func() int {
		cmd := exec.Command(exe, agentArg)
		if err := cmd.Run(); cmd.ProcessState == nil {
			log.Printf("gagal menjalankan program: %v", err)
			return 1
		}
		return cmd.ProcessState.ExitCode()
	}, time.Sleep)
}
