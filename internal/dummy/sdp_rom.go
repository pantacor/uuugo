// Package dummy provides in-process device emulators that speak the real USB
// wire protocols (SDP, SDPS, fastboot) on top of usb.DummyDevice. They let the
// protocol code be exercised end-to-end in `go test` with no hardware, no
// kernel usbfs, and no privileges. The wire constants here are intentionally
// redefined (not imported from the implementation) so the tests encode the
// protocol spec independently of the code under test.
package dummy

import (
	"encoding/binary"
	"fmt"

	"github.com/pantacor/uuugo/internal/usb"
)

// SDP wire constants (the canonical spec values).
const (
	sdpCmdReadMem     = 0x0101
	sdpCmdWriteMem    = 0x0202
	sdpCmdWriteFile   = 0x0404
	sdpCmdErrorStatus = 0x0505
	sdpCmdDCDWrite    = 0x0A0A
	sdpCmdJumpAddr    = 0x0B0B
	sdpCmdSkipDCD     = 0x0C0C

	romWriteAck  = 0x128A8A12
	romStatusAck = 0x88888888
	romOKAck     = 0x900DD009

	habEnabled  = 0x12343412
	habDisabled = 0x56787856
)

// CapturedCmd is a decoded SDP command report (for test assertions).
type CapturedCmd struct {
	Cmd    uint16
	Addr   uint32
	Format uint8
	Count  uint32
	Data   uint32
}

type pendingData struct {
	addr      uint32
	remaining uint32
	buf       []byte
	ack       uint32
	isDCD     bool
}

// SDPRom emulates an i.MX6/7 ROM serial-download HID device.
type SDPRom struct {
	usb.BaseEmulator

	// Captured state for assertions.
	Commands []CapturedCmd
	Writes   map[uint32][]byte // WR_FILE addr -> data
	DCD      []byte
	JumpAddr uint32
	Jumped   bool

	hab       uint32
	respQueue [][]byte
	pending   *pendingData
}

// NewSDPRom builds an SDP ROM emulator (HAB disabled by default).
func NewSDPRom() *SDPRom {
	return &SDPRom{Writes: map[uint32][]byte{}, hab: habDisabled}
}

// SDPEndpoints are the endpoints an i.MX HID ROM exposes.
func SDPEndpoints() []usb.EndpointInfo {
	return []usb.EndpointInfo{
		{Address: 0x01, Attributes: usb.XferInterrupt, MaxPacketSize: 64},
		{Address: 0x81, Attributes: usb.XferInterrupt, MaxPacketSize: 64},
	}
}

func statusReport(reportID byte, status uint32) []byte {
	b := make([]byte, 65)
	b[0] = reportID
	binary.LittleEndian.PutUint32(b[1:5], status)
	return b
}

func (r *SDPRom) queueAck(ack uint32) {
	r.respQueue = append(r.respQueue, statusReport(3, r.hab), statusReport(4, ack))
}

// Out handles an interrupt-OUT report (or SET_REPORT payload): [reportID][body].
func (r *SDPRom) Out(_ uint8, data []byte) error {
	if len(data) < 1 {
		return fmt.Errorf("sdp dummy: empty OUT")
	}
	switch data[0] {
	case 1:
		return r.handleCommand(data[1:])
	case 2:
		return r.handleData(data[1:])
	default:
		return fmt.Errorf("sdp dummy: unexpected report id %d", data[0])
	}
}

// ControlOut handles the HID SET_REPORT control path (forceCtrl). wValue low
// byte is the report id.
func (r *SDPRom) ControlOut(requestType, request uint8, value, _ uint16, data []byte) error {
	if request != 0x09 { // SET_REPORT
		return fmt.Errorf("sdp dummy: unexpected control request 0x%02x", request)
	}
	// data already begins with the report-id byte.
	return r.Out(0, data)
}

func (r *SDPRom) handleCommand(p []byte) error {
	if len(p) < 16 {
		return fmt.Errorf("sdp dummy: short command (%d)", len(p))
	}
	c := CapturedCmd{
		Cmd:    binary.LittleEndian.Uint16(p[0:]),
		Addr:   binary.BigEndian.Uint32(p[2:]),
		Format: p[6],
		Count:  binary.BigEndian.Uint32(p[7:]),
		Data:   binary.BigEndian.Uint32(p[11:]),
	}
	r.Commands = append(r.Commands, c)

	switch c.Cmd {
	case sdpCmdDCDWrite:
		r.pending = &pendingData{addr: c.Addr, remaining: c.Count, ack: romWriteAck, isDCD: true}
	case sdpCmdWriteFile:
		r.pending = &pendingData{addr: c.Addr, remaining: c.Count, ack: romStatusAck}
	case sdpCmdSkipDCD:
		r.queueAck(romOKAck)
	case sdpCmdJumpAddr:
		r.JumpAddr = c.Addr
		r.Jumped = true
		r.queueAck(romOKAck)
	case sdpCmdErrorStatus, sdpCmdReadMem, sdpCmdWriteMem:
		r.queueAck(romStatusAck)
	default:
		return fmt.Errorf("sdp dummy: unknown command 0x%04x", c.Cmd)
	}
	return nil
}

func (r *SDPRom) handleData(p []byte) error {
	if r.pending == nil {
		return fmt.Errorf("sdp dummy: unexpected data report")
	}
	take := r.pending.remaining
	if take > uint32(len(p)) {
		take = uint32(len(p))
	}
	r.pending.buf = append(r.pending.buf, p[:take]...)
	r.pending.remaining -= take
	if r.pending.remaining == 0 {
		if r.pending.isDCD {
			r.DCD = r.pending.buf
		} else {
			r.Writes[r.pending.addr] = r.pending.buf
		}
		r.queueAck(r.pending.ack)
		r.pending = nil
	}
	return nil
}

// In handles an interrupt-IN read, returning the next queued status report.
func (r *SDPRom) In(_ uint8, buf []byte) (int, error) {
	if len(r.respQueue) == 0 {
		return 0, fmt.Errorf("sdp dummy: no queued response")
	}
	resp := r.respQueue[0]
	r.respQueue = r.respQueue[1:]
	return copy(buf, resp), nil
}

// SetHAB switches reported HAB status (habEnabled/habDisabled).
func (r *SDPRom) SetHAB(h uint32) { r.hab = h }

// AllData returns the concatenation of all WR_FILE writes ordered by address.
func (r *SDPRom) WriteAt(addr uint32) ([]byte, bool) {
	d, ok := r.Writes[addr]
	return d, ok
}
