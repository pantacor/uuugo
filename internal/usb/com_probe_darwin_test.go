//go:build darwin && hwtest

// Safe, hardware-free-ish validation of the macOS IOKit COM path. It exercises
// the parts that a compile-time offsetof probe cannot prove — purego's runtime
// dispatch (comCall/SyscallN) and, crucially, the struct-by-value CFUUIDBytes
// marshalled as two uintptr halves in QueryInterface (the risk flagged in
// notes/macos.md).
//
// It is deliberately NON-DISRUPTIVE: for each attached USB device it only does
//
//	IOCreatePlugInInterfaceForService -> QueryInterface(IOUSBDeviceInterface) -> release
//
// It never calls USBDeviceOpen and never issues a transfer, so it cannot seize a
// device from its kernel driver or perturb anything on the host. A successful
// QueryInterface (non-nil interface pointer) proves the COM glue works.
//
//	go test -tags hwtest -run TestCOMQueryInterface ./internal/usb -v
package usb

import (
	"testing"
	"unsafe"
)

func TestCOMQueryInterface(t *testing.T) {
	devs, err := Enumerate()
	if err != nil {
		t.Fatalf("Enumerate: %v", err)
	}
	if len(devs) == 0 {
		t.Skip("no USB devices attached")
	}

	ok, ok500 := 0, 0
	for _, info := range devs {
		svc, err := findService(info)
		if err != nil {
			t.Logf("%s: findService: %v", info.String(), err)
			continue
		}

		var plugin unsafe.Pointer
		var score int32
		kr := ioCreatePlugInInterfaceForService(svc,
			cfUUID(uuidIOUSBDeviceUserClientTypeID), cfUUID(uuidIOCFPlugInInterfaceID),
			&plugin, &score)
		if kr != kIOReturnSuccess || plugin == nil {
			t.Logf("%s: CreatePlugIn failed (0x%x)", info.String(), uint32(kr))
			ioObjectRelease(svc)
			continue
		}

		dev := queryInterface(plugin, uuidIOUSBDeviceInterfaceID)
		if dev == nil {
			t.Errorf("%s: QueryInterface(IOUSBDeviceInterface) returned nil — COM marshalling suspect", info.String())
		} else {
			ok++
			// The seize + DeviceRequestTO path needs the versioned (500)
			// interface; confirm it resolves too (it should on any modern Mac).
			dev500 := queryInterface(plugin, uuidIOUSBDeviceInterfaceID500)
			if dev500 == nil {
				t.Logf("%s: QueryInterface OK (base only, no 500 — timeouts/seize unavailable)", info.String())
			} else {
				ok500++
				t.Logf("%s: QueryInterface OK (base + 500)", info.String())
				comCall(dev500, comRelease)
			}
			comCall(dev, comRelease)
		}
		comCall(plugin, comRelease)
		ioObjectRelease(svc)
	}

	if ok == 0 {
		t.Fatalf("QueryInterface succeeded on 0/%d devices — COM path is broken", len(devs))
	}
	t.Logf("QueryInterface succeeded on %d/%d devices (500 variant on %d)", ok, len(devs), ok500)
}
