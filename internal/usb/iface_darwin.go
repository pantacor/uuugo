//go:build darwin

package usb

import (
	"fmt"
	"runtime"
	"time"
	"unsafe"
)

const kIOUSBFindInterfaceDontCare = 0xFFFF

// usbFindInterfaceRequest mirrors IOUSBFindInterfaceRequest (4x UInt16).
type usbFindInterfaceRequest struct {
	bInterfaceClass    uint16
	bInterfaceSubClass uint16
	bInterfaceProtocol uint16
	bAlternateSetting  uint16
}

// openInterface lazily creates and opens the first USB interface and maps each
// endpoint address to its IOKit pipeRef (pipe 0 is the default control pipe;
// data pipes are numbered 1..GetNumEndpoints). Bulk and interrupt endpoints are
// both reached this way — matching the Linux backend, where one BulkTransfer
// covers both.
func (d *darwinDevice) openInterface() error {
	if d.intfOpen {
		return nil
	}
	req := usbFindInterfaceRequest{
		bInterfaceClass:    kIOUSBFindInterfaceDontCare,
		bInterfaceSubClass: kIOUSBFindInterfaceDontCare,
		bInterfaceProtocol: kIOUSBFindInterfaceDontCare,
		bAlternateSetting:  kIOUSBFindInterfaceDontCare,
	}
	var iter uint32
	hr := comCall(d.dev, devCreateInterfaceIterator,
		uintptr(unsafe.Pointer(&req)), uintptr(unsafe.Pointer(&iter)))
	runtime.KeepAlive(&req)
	if hr != kIOReturnSuccess || iter == 0 {
		return fmt.Errorf("usb: CreateInterfaceIterator failed (0x%x)", uint32(hr))
	}
	defer ioObjectRelease(iter)

	intfService := ioIteratorNext(iter)
	if intfService == 0 {
		return fmt.Errorf("usb: no USB interface found")
	}
	defer ioObjectRelease(intfService)

	var score int32
	kr := ioCreatePlugInInterfaceForService(intfService,
		cfUUID(uuidIOUSBInterfaceUserClientTypeID), cfUUID(uuidIOCFPlugInInterfaceID),
		&d.intfPlugin, &score)
	if kr != kIOReturnSuccess || d.intfPlugin == nil {
		return fmt.Errorf("usb: plugin for interface failed (0x%x)", uint32(kr))
	}
	// Prefer the versioned (500) interface for ReadPipeTO/WritePipeTO + seize;
	// fall back to the base interface on older systems.
	if d.intf = queryInterface(d.intfPlugin, uuidIOUSBInterfaceInterfaceID500); d.intf != nil {
		d.intfV500 = true
	} else {
		d.intf = queryInterface(d.intfPlugin, uuidIOUSBInterfaceInterfaceID)
	}
	if d.intf == nil {
		return fmt.Errorf("usb: QueryInterface(IOUSBInterfaceInterface) failed")
	}

	// Open (seizing from the kernel HID driver if the interface is already
	// claimed — the common case for an i.MX SDP/SDPS ROM). Mark intfOpened
	// immediately so a failure below is still torn down via USBInterfaceClose.
	// Plain open only (like libusb's darwin_claim_interface). The interface-level
	// seize cannot evict a HID dext and only perturbs the device; on exclusive
	// access we signal Open to capture the device (which detaches the driver) and
	// retry.
	if hr = comCall(d.intf, intfUSBInterfaceOpen); hr != kIOReturnSuccess {
		if uint32(hr) == kIOReturnExclusiveAccess {
			return errInterfaceBusy
		}
		return fmt.Errorf("usb: USBInterfaceOpen failed (0x%x) — may need root", uint32(hr))
	}
	d.intfOpened = true

	var numEP uint8
	if hr := comCall(d.intf, intfGetNumEndpoints, uintptr(unsafe.Pointer(&numEP))); hr != kIOReturnSuccess {
		return fmt.Errorf("usb: GetNumEndpoints failed (0x%x)", uint32(hr))
	}
	for pipe := uint8(1); pipe <= numEP; pipe++ {
		var dir, num, xfer, interval uint8
		var maxPkt uint16
		hr := comCall(d.intf, intfGetPipeProperties,
			uintptr(pipe),
			uintptr(unsafe.Pointer(&dir)),
			uintptr(unsafe.Pointer(&num)),
			uintptr(unsafe.Pointer(&xfer)),
			uintptr(unsafe.Pointer(&maxPkt)),
			uintptr(unsafe.Pointer(&interval)))
		if hr != kIOReturnSuccess {
			continue
		}
		// IOKit direction: kUSBOut=0, kUSBIn=1. Reassemble the wire address.
		addr := num & 0x0F
		if dir == 1 {
			addr |= 0x80
		}
		d.pipeForEP[addr] = pipe
	}
	if err := d.startAsync(); err != nil {
		return err
	}
	d.intfOpen = true
	return nil
}

// BulkTransfer performs a bulk or interrupt transfer on the pipe mapped to the
// endpoint, via the ASYNC pipe methods on the interface run loop (see
// async_darwin.go). Direction is taken from the endpoint address bit 7. The
// async path is required: the synchronous IOKit pipe methods abort an
// interrupt-OUT data stream after a device capture, whereas the async ones (used
// by libusb) work.
func (d *darwinDevice) BulkTransfer(endpoint uint8, data []byte, timeout time.Duration) (int, error) {
	if err := d.openInterface(); err != nil {
		return 0, err
	}
	pipe, ok := d.pipeForEP[endpoint]
	if !ok {
		return 0, fmt.Errorf("usb: no pipe for endpoint 0x%02x", endpoint)
	}
	var buf unsafe.Pointer
	var pin runtime.Pinner
	if len(data) > 0 {
		buf = unsafe.Pointer(&data[0])
		pin.Pin(&data[0]) // C accesses the buffer asynchronously, after submit returns
	}
	method, op := intfWritePipeAsync, "bulk write"
	if endpoint&0x80 != 0 {
		method, op = intfReadPipeAsync, "bulk read"
	}
	result, n, timedOut := d.asyncTransfer(method, pipe, buf, uint32(len(data)), timeout)
	pin.Unpin()
	runtime.KeepAlive(data)

	if result == kIOReturnSuccess {
		if endpoint&0x80 != 0 {
			return int(n), nil
		}
		return len(data), nil
	}
	if timedOut {
		return 0, &ErrTimeout{Op: op}
	}
	return 0, usbErr(op, result)
}

// asyncTransfer submits an async pipe read/write and blocks until the run-loop
// thread reports completion. On a Go-side timeout it aborts the pipe, which makes
// the in-flight transfer complete (with kIOReturnAborted); it returns
// (IOReturn, bytesTransferred, timedOut). timeout <= 0 blocks indefinitely.
func (d *darwinDevice) asyncTransfer(method int, pipe uint8, buf unsafe.Pointer, size uint32, timeout time.Duration) (int32, uint32, bool) {
	done := make(chan asyncResult, 1)
	key := asyncRegister(done)
	hr := comCall(d.intf, method, uintptr(pipe), uintptr(buf), uintptr(size), asyncCallbackPtr, key)
	if hr != kIOReturnSuccess {
		asyncCancel(key)
		return hr, 0, false
	}
	if timeout <= 0 {
		r := <-done
		return r.result, r.size, false
	}
	select {
	case r := <-done:
		return r.result, r.size, false
	case <-time.After(timeout):
		comCall(d.intf, intfAbortPipe, uintptr(pipe))
		r := <-done // the aborted transfer still fires the completion callback
		if r.result == kIOReturnSuccess {
			return r.result, r.size, false // completed in the abort race window
		}
		return r.result, r.size, true
	}
}

// startAsync creates the interface's async event source and runs a CFRunLoop for
// it on a dedicated, OS-locked goroutine. Async pipe completions are delivered to
// that run loop, which invokes asyncCallback.
func (d *darwinDevice) startAsync() error {
	if cfRunLoopDefaultMode == nil {
		return fmt.Errorf("usb: kCFRunLoopDefaultMode unavailable")
	}
	var src unsafe.Pointer
	if hr := comCall(d.intf, intfCreateInterfaceAsyncEventSource, uintptr(unsafe.Pointer(&src))); hr != kIOReturnSuccess || src == nil {
		return fmt.Errorf("usb: CreateInterfaceAsyncEventSource failed (0x%x)", uint32(hr))
	}
	d.asyncSrc = src
	d.asyncDone = make(chan struct{})
	ready := make(chan unsafe.Pointer, 1)
	go func() {
		defer close(d.asyncDone)
		runtime.LockOSThread() // the run loop is bound to this thread
		rl := cfRunLoopGetCurrent()
		cfRunLoopAddSource(rl, src, cfRunLoopDefaultMode)
		ready <- rl
		cfRunLoopRun() // processes completions until cfRunLoopStop
		cfRunLoopRemoveSource(rl, src, cfRunLoopDefaultMode)
	}()
	d.asyncRunLoop = <-ready
	return nil
}

// stopAsync stops the run loop and waits for its goroutine to exit, then releases
// the event source. Safe to call when async was never started.
func (d *darwinDevice) stopAsync() {
	if d.asyncRunLoop == nil {
		return
	}
	cfRunLoopStop(d.asyncRunLoop)
	<-d.asyncDone
	d.asyncRunLoop = nil
	if d.asyncSrc != nil {
		cfRelease(d.asyncSrc)
		d.asyncSrc = nil
	}
}
