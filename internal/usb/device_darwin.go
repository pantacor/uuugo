//go:build darwin

package usb

import (
	"fmt"
	"runtime"
	"time"
	"unsafe"
)

// darwinDevice implements Device on top of the IOKit IOUSBDeviceInterface (for
// control transfers + descriptors) and, lazily, the IOUSBInterfaceInterface
// (for bulk/interrupt pipe transfers).
type darwinDevice struct {
	info    DeviceInfo
	service uint32
	plugin  unsafe.Pointer // IOCFPlugInInterface**
	dev     unsafe.Pointer // IOUSBDeviceInterface**
	eps     []EndpointInfo

	intfPlugin unsafe.Pointer
	intf       unsafe.Pointer // IOUSBInterfaceInterface**
	intfOpen   bool
	pipeForEP  map[uint8]uint8 // endpoint address -> pipeRef
}

// Open finds the device, creates its IOKit device interface, opens it, reads the
// endpoints, and selects the first configuration.
func Open(info DeviceInfo) (Device, error) {
	svc, err := findService(info)
	if err != nil {
		return nil, err
	}
	d := &darwinDevice{info: info, service: svc, pipeForEP: map[uint8]uint8{}}

	var score int32
	kr := ioCreatePlugInInterfaceForService(svc,
		cfUUID(uuidIOUSBDeviceUserClientTypeID), cfUUID(uuidIOCFPlugInInterfaceID),
		&d.plugin, &score)
	if kr != kIOReturnSuccess || d.plugin == nil {
		ioObjectRelease(svc)
		return nil, fmt.Errorf("usb: IOCreatePlugInInterfaceForService failed (0x%x)", uint32(kr))
	}
	d.dev = queryInterface(d.plugin, uuidIOUSBDeviceInterfaceID)
	if d.dev == nil {
		d.Close()
		return nil, fmt.Errorf("usb: QueryInterface(IOUSBDeviceInterface) failed")
	}

	// Open the device. macOS may have a kernel driver attached; USBDeviceOpen
	// can fail with kIOReturnExclusiveAccess for HID-class devices, in which
	// case running as root or a Seize variant may be required (see notes).
	if hr := comCall(d.dev, devUSBDeviceOpen); hr != kIOReturnSuccess {
		d.Close()
		return nil, fmt.Errorf("usb: USBDeviceOpen failed (0x%x) — may need root/seize", uint32(hr))
	}

	eps, cfgVal, err := d.readEndpoints()
	if err != nil {
		d.Close()
		return nil, err
	}
	d.eps = eps
	if cfgVal != 0 {
		comCall(d.dev, devSetConfiguration, uintptr(cfgVal))
	}
	return d, nil
}

// readEndpoints fetches the first configuration descriptor and parses its
// interface-0 endpoints, reusing the shared descriptor walker.
func (d *darwinDevice) readEndpoints() ([]EndpointInfo, byte, error) {
	var descPtr unsafe.Pointer
	hr := comCall(d.dev, devGetConfigurationDescriptorPtr, 0, uintptr(unsafe.Pointer(&descPtr)))
	if hr != kIOReturnSuccess || descPtr == nil {
		return nil, 0, fmt.Errorf("usb: GetConfigurationDescriptorPtr failed (0x%x)", uint32(hr))
	}
	// Config descriptor: bLength(0), bDescriptorType(1)=2, wTotalLength(2..3).
	hdr := unsafe.Slice((*byte)(descPtr), 4)
	total := int(hdr[2]) | int(hdr[3])<<8
	if total < 9 || total > 0x10000 {
		return nil, 0, fmt.Errorf("usb: bad config wTotalLength %d", total)
	}
	blob := make([]byte, total)
	copy(blob, unsafe.Slice((*byte)(descPtr), total))
	cfgVal := blob[5] // bConfigurationValue
	eps, err := parseEndpoints(blob)
	return eps, cfgVal, err
}

// devRequest is the IOUSBDevRequest struct (LP64 layout, 24 bytes).
type devRequest struct {
	bmRequestType uint8
	bRequest      uint8
	wValue        uint16
	wIndex        uint16
	wLength       uint16
	_             uint16 // pad to 8-byte align pData
	pData         uint64
	wLenDone      uint32
	_             uint32 // tail pad
}

func (d *darwinDevice) ControlTransfer(requestType, request uint8, value, index uint16, data []byte, _ time.Duration) (int, error) {
	req := devRequest{
		bmRequestType: requestType,
		bRequest:      request,
		wValue:        value,
		wIndex:        index,
		wLength:       uint16(len(data)),
	}
	if len(data) > 0 {
		req.pData = uint64(uintptr(unsafe.Pointer(&data[0])))
	}
	hr := comCall(d.dev, devDeviceRequest, uintptr(unsafe.Pointer(&req)))
	runtime.KeepAlive(data)
	if hr != kIOReturnSuccess {
		return 0, fmt.Errorf("usb control: DeviceRequest failed (0x%x)", uint32(hr))
	}
	return int(req.wLenDone), nil
}

func (d *darwinDevice) Endpoints() []EndpointInfo { return d.eps }
func (d *darwinDevice) Info() DeviceInfo          { return d.info }

func (d *darwinDevice) Close() error {
	if d.intf != nil {
		if d.intfOpen {
			comCall(d.intf, intfUSBInterfaceClose)
		}
		comCall(d.intf, comRelease)
		d.intf = nil
	}
	if d.intfPlugin != nil {
		comCall(d.intfPlugin, comRelease)
		d.intfPlugin = nil
	}
	if d.dev != nil {
		comCall(d.dev, devUSBDeviceClose)
		comCall(d.dev, comRelease)
		d.dev = nil
	}
	if d.plugin != nil {
		comCall(d.plugin, comRelease)
		d.plugin = nil
	}
	if d.service != 0 {
		ioObjectRelease(d.service)
		d.service = 0
	}
	return nil
}
