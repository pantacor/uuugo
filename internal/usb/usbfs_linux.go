//go:build linux

package usb

import (
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// ---------------------------------------------------------------------------
// Linux usbfs ioctl plumbing (replaces libusb).
//
// The structs below mirror <linux/usbdevice_fs.h> exactly for the amd64/arm64
// LP64 layout. The ioctl request numbers are derived with the standard _IOC
// encoding using the Go struct sizes, so they stay correct as long as the
// structs match the kernel ABI.
// ---------------------------------------------------------------------------

const (
	iocNone  = 0
	iocWrite = 1
	iocRead  = 2

	iocNRShift   = 0
	iocTypeShift = 8
	iocSizeShift = 16
	iocDirShift  = 30

	usbfsType = 'U'
)

func ioc(dir, typ, nr, size uintptr) uintptr {
	return (dir << iocDirShift) | (typ << iocTypeShift) | (nr << iocNRShift) | (size << iocSizeShift)
}

type ctrltransfer struct {
	bRequestType uint8
	bRequest     uint8
	wValue       uint16
	wIndex       uint16
	wLength      uint16
	timeout      uint32 // milliseconds
	data         uint64 // void*
}

type bulktransfer struct {
	ep      uint32
	len     uint32
	timeout uint32 // milliseconds
	_       uint32 // pad to 8-byte align the pointer
	data    uint64 // void*
}

type disconnectclaim struct {
	iface  uint32
	flags  uint32
	driver [256]byte
}

const (
	disconnectClaimIfDriver     = 0x01
	disconnectClaimExceptDriver = 0x02
)

var (
	usbdevfsControl         = ioc(iocWrite|iocRead, usbfsType, 0, unsafe.Sizeof(ctrltransfer{}))
	usbdevfsBulk            = ioc(iocWrite|iocRead, usbfsType, 2, unsafe.Sizeof(bulktransfer{}))
	usbdevfsClaimInterface  = ioc(iocRead, usbfsType, 15, unsafe.Sizeof(uint32(0)))
	usbdevfsReleaseIface    = ioc(iocRead, usbfsType, 16, unsafe.Sizeof(uint32(0)))
	usbdevfsDisconnectClaim = ioc(iocWrite|iocRead, usbfsType, 27, unsafe.Sizeof(disconnectclaim{}))
	usbdevfsClearHalt       = ioc(iocRead, usbfsType, 21, unsafe.Sizeof(uint32(0)))
	usbdevfsReset           = ioc(iocNone, usbfsType, 20, 0)
)

// usbfsDevice is the real-hardware implementation of Device.
type usbfsDevice struct {
	fd      int
	info    DeviceInfo
	eps     []EndpointInfo
	ifaceNo uint32
}

// Open opens a usbfs device node, claims interface 0 (detaching any bound
// kernel driver), and parses its endpoints. It is the native equivalent of
// libusb_open + claim_interface + get_active_config_descriptor.
func Open(info DeviceInfo) (Device, error) {
	fd, err := syscall.Open(info.DevNode, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", info.DevNode, err)
	}
	d := &usbfsDevice{fd: fd, info: info, ifaceNo: 0}

	eps, err := d.readEndpoints()
	if err != nil {
		syscall.Close(fd)
		return nil, err
	}
	d.eps = eps

	if err := d.claim(); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return d, nil
}

func (d *usbfsDevice) claim() error {
	// DISCONNECT_CLAIM atomically detaches whatever driver is bound and claims
	// the interface for us — the kernel equivalent of libusb's detach + claim.
	dc := disconnectclaim{iface: d.ifaceNo, flags: disconnectClaimExceptDriver}
	if err := d.ioctl(usbdevfsDisconnectClaim, unsafe.Pointer(&dc)); err != nil {
		// Fall back to a plain claim (e.g. kernel too old for DISCONNECT_CLAIM).
		iface := d.ifaceNo
		if err2 := d.ioctl(usbdevfsClaimInterface, unsafe.Pointer(&iface)); err2 != nil {
			return fmt.Errorf("claim interface: %v (disconnect_claim: %v)", err2, err)
		}
	}
	return nil
}

func (d *usbfsDevice) ioctl(req uintptr, arg unsafe.Pointer) error {
	for {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(d.fd), req, uintptr(arg))
		if errno == 0 {
			return nil
		}
		if errno == syscall.EINTR {
			continue
		}
		return errno
	}
}

// ioctlN behaves like ioctl but returns the kernel's non-negative return value
// (used by CONTROL/BULK to report the number of bytes transferred).
func (d *usbfsDevice) ioctlN(req uintptr, arg unsafe.Pointer) (int, error) {
	for {
		r1, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(d.fd), req, uintptr(arg))
		if errno == 0 {
			return int(r1), nil
		}
		if errno == syscall.EINTR {
			continue
		}
		return 0, errno
	}
}

func (d *usbfsDevice) ControlTransfer(requestType, request uint8, value, index uint16, data []byte, timeout time.Duration) (int, error) {
	ct := ctrltransfer{
		bRequestType: requestType,
		bRequest:     request,
		wValue:       value,
		wIndex:       index,
		wLength:      uint16(len(data)),
		timeout:      uint32(timeout / time.Millisecond),
	}
	if len(data) > 0 {
		ct.data = uint64(uintptr(unsafe.Pointer(&data[0])))
	}
	n, err := d.ioctlN(usbdevfsControl, unsafe.Pointer(&ct))
	runtime.KeepAlive(data)
	if err != nil {
		return 0, mapErr("control", err)
	}
	return n, nil
}

func (d *usbfsDevice) BulkTransfer(endpoint uint8, data []byte, timeout time.Duration) (int, error) {
	bt := bulktransfer{
		ep:      uint32(endpoint),
		len:     uint32(len(data)),
		timeout: uint32(timeout / time.Millisecond),
	}
	if len(data) > 0 {
		bt.data = uint64(uintptr(unsafe.Pointer(&data[0])))
	}
	n, err := d.ioctlN(usbdevfsBulk, unsafe.Pointer(&bt))
	runtime.KeepAlive(data)
	if err != nil {
		return 0, mapErr("bulk", err)
	}
	return n, nil
}

func (d *usbfsDevice) ClearHalt(endpoint uint8) error {
	ep := uint32(endpoint)
	return d.ioctl(usbdevfsClearHalt, unsafe.Pointer(&ep))
}

func (d *usbfsDevice) Endpoints() []EndpointInfo { return d.eps }
func (d *usbfsDevice) Info() DeviceInfo          { return d.info }

func (d *usbfsDevice) Close() error {
	if d.fd < 0 {
		return nil
	}
	iface := d.ifaceNo
	_ = d.ioctl(usbdevfsReleaseIface, unsafe.Pointer(&iface))
	err := syscall.Close(d.fd)
	d.fd = -1
	return err
}

// readEndpoints reads the raw descriptor blob from the usbfs node (which, when
// read from offset 0, yields the device descriptor followed by every
// configuration descriptor) and extracts interface 0 / alt setting 0.
func (d *usbfsDevice) readEndpoints() ([]EndpointInfo, error) {
	buf := make([]byte, 4096)
	n, err := syscall.Pread(d.fd, buf, 0)
	if err != nil {
		return nil, fmt.Errorf("read descriptors: %w", err)
	}
	eps, err := parseEndpoints(buf[:n])
	if err != nil {
		return nil, err
	}
	return eps, nil
}

func mapErr(op string, err error) error {
	if errno, ok := err.(syscall.Errno); ok {
		switch errno {
		case syscall.ETIMEDOUT:
			return &ErrTimeout{Op: op}
		}
	}
	return fmt.Errorf("usb %s: %w", op, err)
}
