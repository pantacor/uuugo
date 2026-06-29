//go:build darwin

// Asynchronous USB pipe transfers on macOS.
//
// The synchronous IOKit pipe methods (ReadPipe/WritePipe and their *TO variants)
// misbehave after a device has been captured (USBDeviceReEnumerate): an
// interrupt-OUT data stream aborts mid-transfer. libusb avoids this by using the
// ASYNC pipe methods (ReadPipeAsync/WritePipeAsync) driven by a CFRunLoop, so we
// do the same. Each open interface runs a CFRunLoop on a dedicated, OS-locked
// goroutine; a transfer is submitted with a completion callback and the caller
// blocks until the callback fires (or a watchdog aborts the pipe on timeout).
package usb

import (
	"sync"
)

// asyncResult carries an async transfer's outcome from the run-loop thread back
// to the submitting goroutine.
type asyncResult struct {
	result int32  // IOReturn
	size   uint32 // bytes actually transferred
}

// asyncReg maps a refcon key to the channel awaiting that transfer's completion.
// A key (not a Go pointer) is passed through C as the callback refcon so no Go
// pointer escapes into C.
var (
	asyncMu  sync.Mutex
	asyncSeq uintptr
	asyncReg = map[uintptr]chan asyncResult{}
)

func asyncRegister(done chan asyncResult) uintptr {
	asyncMu.Lock()
	asyncSeq++
	if asyncSeq == 0 {
		asyncSeq++ // 0 is reserved (unused refcon)
	}
	key := asyncSeq
	asyncReg[key] = done
	asyncMu.Unlock()
	return key
}

// asyncCancel drops a registration whose transfer was never actually submitted.
func asyncCancel(key uintptr) {
	asyncMu.Lock()
	delete(asyncReg, key)
	asyncMu.Unlock()
}

// asyncCallback is IOAsyncCallback1: void(*)(void *refcon, IOReturn result,
// void *arg0). It runs on the interface's run-loop thread when a pipe transfer
// completes; arg0 is the number of bytes transferred. It hands the result to the
// waiting goroutine. (Registered as a C function pointer via purego.NewCallback.)
func asyncCallback(refcon, result, arg0 uintptr) uintptr {
	asyncMu.Lock()
	done := asyncReg[refcon]
	delete(asyncReg, refcon)
	asyncMu.Unlock()
	if done != nil {
		done <- asyncResult{result: int32(uint32(result)), size: uint32(arg0)}
	}
	return 0
}
