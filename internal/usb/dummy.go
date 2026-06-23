package usb

import (
	"fmt"
	"time"
)

// Emulator is the device-side of the dummy server: it receives the USB
// transfers a host issues and produces responses. Concrete emulators (an i.MX
// SDP ROM, an SDPS streaming ROM, a fastboot device) live in internal/dummy
// and embed BaseEmulator so they only override the transfer kinds they use.
//
// This is the "dummy server that speaks the right USB protocol": the protocol
// code under test drives a DummyDevice exactly as it would real silicon, but
// every byte is observed and validated in-process — no kernel, no hardware, no
// privileges, runs in CI on any OS.
type Emulator interface {
	// ControlOut handles a host->device control transfer (e.g. HID SET_REPORT).
	ControlOut(requestType, request uint8, value, index uint16, data []byte) error
	// ControlIn handles a device->host control transfer; fill buf, return n.
	ControlIn(requestType, request uint8, value, index uint16, buf []byte) (int, error)
	// Out handles a bulk/interrupt OUT transfer on endpoint ep.
	Out(ep uint8, data []byte) error
	// In handles a bulk/interrupt IN transfer on endpoint ep; fill buf, return n.
	In(ep uint8, buf []byte) (int, error)
}

// BaseEmulator provides default "unsupported" implementations. Embed it.
type BaseEmulator struct{}

func (BaseEmulator) ControlOut(uint8, uint8, uint16, uint16, []byte) error {
	return fmt.Errorf("dummy: unexpected control OUT")
}
func (BaseEmulator) ControlIn(uint8, uint8, uint16, uint16, []byte) (int, error) {
	return 0, fmt.Errorf("dummy: unexpected control IN")
}
func (BaseEmulator) Out(uint8, []byte) error       { return fmt.Errorf("dummy: unexpected bulk OUT") }
func (BaseEmulator) In(uint8, []byte) (int, error) { return 0, fmt.Errorf("dummy: unexpected bulk IN") }

// DummyDevice is an in-process Device backed by an Emulator.
type DummyDevice struct {
	emu  Emulator
	eps  []EndpointInfo
	info DeviceInfo
}

// NewDummy builds a dummy device with the given endpoints and emulator.
func NewDummy(info DeviceInfo, eps []EndpointInfo, emu Emulator) *DummyDevice {
	return &DummyDevice{emu: emu, eps: eps, info: info}
}

func (d *DummyDevice) ControlTransfer(requestType, request uint8, value, index uint16, data []byte, _ time.Duration) (int, error) {
	if requestType&0x80 != 0 { // device-to-host (IN)
		return d.emu.ControlIn(requestType, request, value, index, data)
	}
	if err := d.emu.ControlOut(requestType, request, value, index, data); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (d *DummyDevice) BulkTransfer(endpoint uint8, data []byte, _ time.Duration) (int, error) {
	if endpoint&0x80 != 0 { // IN
		return d.emu.In(endpoint, data)
	}
	if err := d.emu.Out(endpoint, data); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (d *DummyDevice) Endpoints() []EndpointInfo { return d.eps }
func (d *DummyDevice) Info() DeviceInfo          { return d.info }
func (d *DummyDevice) Close() error              { return nil }

// Emulator returns the underlying emulator (so tests can inspect captured state).
func (d *DummyDevice) Emu() Emulator { return d.emu }
