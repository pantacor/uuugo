// Package usb provides a native (cgo-free) USB device-access layer that
// replaces libusb for the purposes of uuugo. On Linux it talks to the kernel
// usbfs character devices under /dev/bus/usb via ioctls; the same Device
// interface is implemented by the in-process dummy server used by the tests,
// so the protocol code is identical whether it drives real silicon or a fake.
package usb

import (
	"fmt"
	"time"
)

// Endpoint directions, encoded in the high bit of an endpoint address, exactly
// as on the wire (bEndpointAddress bit 7).
const (
	DirOut uint8 = 0x00
	DirIn  uint8 = 0x80
)

// Endpoint transfer types (bmAttributes & 0x3).
const (
	XferControl   uint8 = 0
	XferIso       uint8 = 1
	XferBulk      uint8 = 2
	XferInterrupt uint8 = 3
)

// Control-transfer bmRequestType bits (USB spec 9.3).
const (
	RequestTypeStandard = 0x00 << 5
	RequestTypeClass    = 0x01 << 5
	RequestTypeVendor   = 0x02 << 5

	RecipientDevice    = 0x00
	RecipientInterface = 0x01
	RecipientEndpoint  = 0x02

	EndpointOut = 0x00
	EndpointIn  = 0x80
)

// EndpointInfo describes one endpoint of the active interface.
type EndpointInfo struct {
	Address       uint8 // bEndpointAddress, incl. direction bit
	Attributes    uint8 // bmAttributes
	MaxPacketSize int   // wMaxPacketSize
}

// Dir returns DirIn or DirOut for the endpoint.
func (e EndpointInfo) Dir() uint8 { return e.Address & 0x80 }

// Type returns the transfer type (XferBulk, XferInterrupt, ...).
func (e EndpointInfo) Type() uint8 { return e.Attributes & 0x3 }

// DeviceInfo identifies a USB device discovered during enumeration.
type DeviceInfo struct {
	VID, PID  uint16
	BCDDevice uint16 // bcdDevice version
	Bus, Addr int    // USB bus number and device address
	Path      string // physical port path, e.g. "1-3.2" (matches uuu's usbpath)
	Serial    string // iSerial string, if readable
	DevNode   string // /dev/bus/usb/BBB/DDD
}

func (d DeviceInfo) String() string {
	return fmt.Sprintf("%04x:%04x bcd=%04x bus=%d addr=%d path=%s", d.VID, d.PID, d.BCDDevice, d.Bus, d.Addr, d.Path)
}

// Device is the transport contract shared by real hardware and the dummy
// server. It deliberately mirrors the small subset of libusb that libuuu
// actually uses: synchronous control and bulk/interrupt transfers plus
// endpoint discovery. On Linux, kernel usb_bulk_msg routes a USBDEVFS_BULK
// request to either a bulk or an interrupt URB based on the endpoint type, so
// a single Bulk method covers both — just like libusb_bulk_transfer and
// libusb_interrupt_transfer collapse for our needs.
type Device interface {
	// ControlTransfer issues a SETUP transaction. For IN transfers (bit 7 of
	// requestType set) data is filled and the count of bytes read is returned;
	// for OUT transfers data is sent and len(data) is returned on success.
	ControlTransfer(requestType, request uint8, value, index uint16, data []byte, timeout time.Duration) (int, error)

	// BulkTransfer moves data on the given endpoint. Direction is taken from
	// the endpoint address (bit 7). Works for both bulk and interrupt
	// endpoints. Returns the number of bytes actually transferred.
	BulkTransfer(endpoint uint8, data []byte, timeout time.Duration) (int, error)

	// Endpoints lists the endpoints of the active interface (alt setting 0).
	Endpoints() []EndpointInfo

	// Info returns identifying metadata about the device.
	Info() DeviceInfo

	// Close releases the interface and any OS handles.
	Close() error
}

// ErrTimeout is returned (wrapped) when a transfer exceeds its deadline. The
// protocol layer retries on timeouts the same way libuuu's TransBase does.
type ErrTimeout struct{ Op string }

func (e *ErrTimeout) Error() string { return "usb: timeout on " + e.Op }
func (e *ErrTimeout) Timeout() bool { return true }
