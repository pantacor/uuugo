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
	d.intf = queryInterface(d.intfPlugin, uuidIOUSBInterfaceInterfaceID)
	if d.intf == nil {
		return fmt.Errorf("usb: QueryInterface(IOUSBInterfaceInterface) failed")
	}
	if hr := comCall(d.intf, intfUSBInterfaceOpen); hr != kIOReturnSuccess {
		return fmt.Errorf("usb: USBInterfaceOpen failed (0x%x) — may need root/seize", uint32(hr))
	}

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
	d.intfOpen = true
	return nil
}

// BulkTransfer performs a bulk or interrupt transfer on the pipe mapped to the
// endpoint. Direction is taken from the endpoint address bit 7. The base IOKit
// ReadPipe/WritePipe are synchronous and do not take a timeout (the timeout
// argument is accepted for interface parity; ReadPipeTO/WritePipeTO from a
// versioned interface would honor it).
func (d *darwinDevice) BulkTransfer(endpoint uint8, data []byte, _ time.Duration) (int, error) {
	if err := d.openInterface(); err != nil {
		return 0, err
	}
	pipe, ok := d.pipeForEP[endpoint]
	if !ok {
		return 0, fmt.Errorf("usb: no pipe for endpoint 0x%02x", endpoint)
	}
	var bufPtr uintptr
	if len(data) > 0 {
		bufPtr = uintptr(unsafe.Pointer(&data[0]))
	}
	if endpoint&0x80 != 0 { // IN
		size := uint32(len(data))
		hr := comCall(d.intf, intfReadPipe, uintptr(pipe), bufPtr, uintptr(unsafe.Pointer(&size)))
		runtime.KeepAlive(data)
		if hr != kIOReturnSuccess {
			return 0, fmt.Errorf("usb bulk read: ReadPipe failed (0x%x)", uint32(hr))
		}
		return int(size), nil
	}
	// OUT
	hr := comCall(d.intf, intfWritePipe, uintptr(pipe), bufPtr, uintptr(uint32(len(data))))
	runtime.KeepAlive(data)
	if hr != kIOReturnSuccess {
		return 0, fmt.Errorf("usb bulk write: WritePipe failed (0x%x)", uint32(hr))
	}
	return len(data), nil
}
