//go:build darwin

package usb

import (
	"errors"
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
	dev     unsafe.Pointer // IOUSBDeviceInterface(500)**
	devV500 bool           // dev is the 500 variant (has *Seize / DeviceRequestTO)
	eps     []EndpointInfo

	intfPlugin unsafe.Pointer
	intf       unsafe.Pointer  // IOUSBInterfaceInterface(500)**
	intfV500   bool            // intf is the 500 variant (has *Seize / *PipeTO)
	intfOpened bool            // USBInterfaceOpen succeeded -> Close must close it
	intfOpen   bool            // interface fully set up (pipes mapped) -> reuse
	pipeForEP  map[uint8]uint8 // endpoint address -> pipeRef

	// Async transfer event loop (async_darwin.go).
	asyncSrc     unsafe.Pointer // CFRunLoopSourceRef for the interface
	asyncRunLoop unsafe.Pointer // CFRunLoopRef of the run-loop goroutine
	asyncDone    chan struct{}  // closed when the run-loop goroutine exits
}

// errInterfaceBusy means a kernel driver owns the interface (USBInterfaceOpen
// returned kIOReturnExclusiveAccess). On macOS this is the norm for the HID-class
// i.MX SDP/SDPS ROM, whose interface a HID DriverKit dext holds; Open recovers by
// re-opening with device capture.
var errInterfaceBusy = errors.New("usb: interface busy (kernel driver attached)")

// Open finds the device, opens it, reads endpoints, selects the configuration and
// claims the interface, capturing the device from a kernel driver when needed
// (USBDeviceReEnumerate) — how libusb claims a HID-class i.MX ROM on macOS.
// Capture needs root.
func Open(info DeviceInfo) (Device, error) {
	d := &darwinDevice{info: info, pipeForEP: map[uint8]uint8{}}
	if err := d.bringUp(); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// bringUp opens the device, then claims its interface. It captures the device
// (USBDeviceReEnumerate) ONLY if the interface is actually owned by a kernel
// driver — i.e. USBInterfaceOpen returns kIOReturnExclusiveAccess. This mirrors
// libusb/uuu, which detach the kernel driver only when one is attached
// (kernel_driver_active). Capturing a device that does NOT need it re-enumerates
// it needlessly and disrupts an in-progress protocol (e.g. an i.MX SPL whose HID
// dext has not yet attached), which aborted the subsequent data write.
func (d *darwinDevice) bringUp() error {
	svc, err := findService(d.info)
	if err != nil {
		return err
	}
	d.service = svc
	if err := d.makeDeviceInterface(); err != nil {
		return err
	}
	if err := d.openDevice(); err != nil {
		return err
	}
	if err := d.loadConfig(); err != nil {
		return err
	}

	err = d.openInterface()
	if errors.Is(err, errInterfaceBusy) {
		// A kernel driver (e.g. the HID dext) owns the interface — capture and retry.
		d.dropInterface()
		if cerr := d.captureDevice(); cerr != nil {
			return cerr
		}
		if lerr := d.loadConfig(); lerr != nil {
			return lerr
		}
		err = d.openInterface()
	}
	return err
}

// loadConfig reads the configuration descriptor (filling d.eps) and issues
// SET_CONFIGURATION, which instantiates the interface nubs that
// CreateInterfaceIterator walks.
func (d *darwinDevice) loadConfig() error {
	eps, cfgVal, _, err := d.readEndpoints()
	if err != nil {
		return err
	}
	d.eps = eps
	if cfgVal != 0 {
		if hr := comCall(d.dev, devSetConfiguration, uintptr(cfgVal)); hr != kIOReturnSuccess {
			return fmt.Errorf("usb: SetConfiguration(%d) failed (0x%x)", cfgVal, uint32(hr))
		}
	}
	return nil
}

// dropInterface releases a half-claimed interface so the claim can be retried
// (e.g. after a device capture).
func (d *darwinDevice) dropInterface() {
	if d.intf != nil {
		comCall(d.intf, comRelease)
		d.intf = nil
	}
	if d.intfPlugin != nil {
		comCall(d.intfPlugin, comRelease)
		d.intfPlugin = nil
	}
	d.intfV500 = false
	d.intfOpened = false
	d.intfOpen = false
	d.pipeForEP = map[uint8]uint8{}
}

// makeDeviceInterface creates the CFPlugin and queries the IOKit device
// interface, preferring the versioned (500) variant (DeviceRequestTO, seize,
// ReEnumerate) and falling back to the base interface on older systems.
func (d *darwinDevice) makeDeviceInterface() error {
	var score int32
	kr := ioCreatePlugInInterfaceForService(d.service,
		cfUUID(uuidIOUSBDeviceUserClientTypeID), cfUUID(uuidIOCFPlugInInterfaceID),
		&d.plugin, &score)
	if kr != kIOReturnSuccess || d.plugin == nil {
		return fmt.Errorf("usb: IOCreatePlugInInterfaceForService failed (0x%x)", uint32(kr))
	}
	if d.dev = queryInterface(d.plugin, uuidIOUSBDeviceInterfaceID500); d.dev != nil {
		d.devV500 = true
	} else {
		d.dev = queryInterface(d.plugin, uuidIOUSBDeviceInterfaceID)
	}
	if d.dev == nil {
		return fmt.Errorf("usb: QueryInterface(IOUSBDeviceInterface) failed")
	}
	return nil
}

// openDevice opens the IOKit device interface, preferring USBDeviceOpenSeize
// (500 interface) over a plain open. Seize alone does not evict a HID dext that
// owns the interface — that needs captureDevice — but it is the right first step.
//
// It retries on kIOReturnExclusiveAccess: right after a stage transition (an SDP
// ROM jumping to its SPL, which re-enumerates) the freshly-appeared device is
// briefly still settling / being claimed by the kernel, so the first open can
// transiently fail. Other errors (and a persistent exclusive access — likely "not
// root") return immediately once the deadline passes.
func (d *darwinDevice) openDevice() error {
	deadline := time.Now().Add(3 * time.Second)
	for {
		hr := d.tryOpen()
		if hr == kIOReturnSuccess {
			return nil
		}
		if uint32(hr) != kIOReturnExclusiveAccess || !time.Now().Before(deadline) {
			return fmt.Errorf("usb: USBDeviceOpen failed (0x%x) — may need root", uint32(hr))
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// tryOpen attempts a single device open, preferring seize on the 500 interface.
func (d *darwinDevice) tryOpen() int32 {
	if d.devV500 {
		if hr := comCall(d.dev, devUSBDeviceOpenSeize); hr == kIOReturnSuccess {
			return hr
		}
	}
	return comCall(d.dev, devUSBDeviceOpen)
}

// captureDevice re-enumerates the device in capture mode, which terminates every
// kernel driver attached to the device and its interfaces — including the HID
// DriverKit dext that owns an i.MX SDP/SDPS ROM. This is exactly how libusb (and
// thus NXP uuu) claims a HID i.MX device on macOS. Capture needs root. The device
// stays on the bus but must be re-opened, so the same device-interface object is
// closed and re-opened (keeping the object preserves the capture).
func (d *darwinDevice) captureDevice() error {
	if !d.devV500 {
		return fmt.Errorf("usb: device capture unavailable (no IOUSBDeviceInterface500)")
	}
	if hr := comCall(d.dev, devUSBDeviceReEnumerate, uintptr(uint32(kUSBReEnumerateCaptureDeviceMask))); hr != kIOReturnSuccess {
		return fmt.Errorf("usb: device capture (USBDeviceReEnumerate) failed (0x%x) — needs root", uint32(hr))
	}
	// Re-enumeration is asynchronous (the device briefly drops and returns), and
	// macOS has no atomic detach like Linux's USBDEVFS_DISCONNECT_CLAIM. Rather
	// than sleep a fixed guess, poll the re-open until the device is back. The same
	// device-interface object is reused, which preserves the capture.
	comCall(d.dev, devUSBDeviceClose)
	deadline := time.Now().Add(3 * time.Second)
	for {
		hr := comCall(d.dev, devUSBDeviceOpenSeize)
		if hr == kIOReturnSuccess {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("usb: re-open after capture failed (0x%x)", uint32(hr))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// readEndpoints fetches the first configuration descriptor, parses its
// interface-0 endpoints, and reports bConfigurationValue and whether the first
// interface is HID-class (which on macOS means a kernel dext owns it).
func (d *darwinDevice) readEndpoints() (eps []EndpointInfo, cfgVal byte, hidClass bool, err error) {
	var descPtr unsafe.Pointer
	hr := comCall(d.dev, devGetConfigurationDescriptorPtr, 0, uintptr(unsafe.Pointer(&descPtr)))
	if hr != kIOReturnSuccess || descPtr == nil {
		return nil, 0, false, fmt.Errorf("usb: GetConfigurationDescriptorPtr failed (0x%x)", uint32(hr))
	}
	// Config descriptor: bLength(0), bDescriptorType(1)=2, wTotalLength(2..3).
	hdr := unsafe.Slice((*byte)(descPtr), 4)
	total := int(hdr[2]) | int(hdr[3])<<8
	if total < 9 || total > 0x10000 {
		return nil, 0, false, fmt.Errorf("usb: bad config wTotalLength %d", total)
	}
	blob := make([]byte, total)
	copy(blob, unsafe.Slice((*byte)(descPtr), total))
	cfgVal = blob[5] // bConfigurationValue
	hidClass = firstInterfaceIsHID(blob)
	eps, err = parseEndpoints(blob)
	return eps, cfgVal, hidClass, err
}

// firstInterfaceIsHID reports whether the first interface descriptor in a config
// blob has bInterfaceClass == 3 (HID). The blob is a chain of descriptors, each
// [bLength, bDescriptorType, ...]; an interface descriptor (type 4) carries
// bInterfaceClass at offset 5.
func firstInterfaceIsHID(blob []byte) bool {
	const dtInterface, classHID = 4, 3
	for i := 0; i+1 < len(blob); {
		l := int(blob[i])
		if l < 2 {
			break
		}
		if blob[i+1] == dtInterface && i+5 < len(blob) {
			return blob[i+5] == classHID
		}
		i += l
	}
	return false
}

// devRequest is the IOUSBDevRequest struct (LP64 layout, 24 bytes). Field
// offsets match the SDK exactly (verified by offsetof probe, see notes/macos.md):
// bmRequestType@0, bRequest@1, wValue@2, wIndex@4, wLength@6, pData@8,
// wLenDone@16. wLength ends at offset 8, which is already 8-byte aligned, so no
// padding precedes pData; the only pad is the 4-byte tail after wLenDone.
type devRequest struct {
	bmRequestType uint8
	bRequest      uint8
	wValue        uint16
	wIndex        uint16
	wLength       uint16
	pData         uint64
	wLenDone      uint32
	_             uint32 // tail pad to sizeof 24
}

// devRequestTO is IOUSBDevRequestTO: devRequest plus two UInt32 timeout fields
// (milliseconds). Verified layout: sizeof 32, pData@8, wLenDone@16,
// noDataTimeout@20, completionTimeout@24.
type devRequestTO struct {
	bmRequestType     uint8
	bRequest          uint8
	wValue            uint16
	wIndex            uint16
	wLength           uint16
	pData             uint64
	wLenDone          uint32
	noDataTimeout     uint32
	completionTimeout uint32
	_                 uint32 // tail pad to sizeof 32
}

func (d *darwinDevice) ControlTransfer(requestType, request uint8, value, index uint16, data []byte, timeout time.Duration) (int, error) {
	var pData uint64
	if len(data) > 0 {
		pData = uint64(uintptr(unsafe.Pointer(&data[0])))
	}
	var hr int32
	var wLenDone uint32
	if d.devV500 {
		// DeviceRequestTO honors the caller's deadline (0 ms => no timeout).
		ms := uint32(timeout / time.Millisecond)
		req := devRequestTO{
			bmRequestType: requestType, bRequest: request,
			wValue: value, wIndex: index, wLength: uint16(len(data)),
			pData: pData, noDataTimeout: ms, completionTimeout: ms,
		}
		hr = comCall(d.dev, devDeviceRequestTO, uintptr(unsafe.Pointer(&req)))
		wLenDone = req.wLenDone
	} else {
		req := devRequest{
			bmRequestType: requestType, bRequest: request,
			wValue: value, wIndex: index, wLength: uint16(len(data)),
			pData: pData,
		}
		hr = comCall(d.dev, devDeviceRequest, uintptr(unsafe.Pointer(&req)))
		wLenDone = req.wLenDone
	}
	runtime.KeepAlive(data) // data is referenced only via pData (a non-pointer uint64)
	if hr != kIOReturnSuccess {
		return 0, usbErr("control", hr)
	}
	return int(wLenDone), nil
}

func (d *darwinDevice) Endpoints() []EndpointInfo { return d.eps }
func (d *darwinDevice) Info() DeviceInfo          { return d.info }

func (d *darwinDevice) Close() error {
	d.stopAsync()
	if d.intf != nil {
		if d.intfOpened {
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
