package dummy

import (
	"encoding/binary"
	"fmt"

	"github.com/pantacor/uuugo/internal/usb"
)

// SDPSRom emulates the streaming SDPS ROM (i.MX8/8M/95). It accumulates the
// report-ID-2 data stream and optionally validates a leading BLTC CBW.
type SDPSRom struct {
	usb.BaseEmulator

	HasCBW     bool
	CBW        []byte
	CBWXfer    uint32 // XferLength (LE @ +8)
	CBWCdbLen  uint32 // Cdb.Length (BE @ +16, decoded)
	ChunkSizes []int  // payload size of each report-ID-2 (to assert 1024 vs 1020)

	received []byte
}

// NewSDPSRom builds an SDPS ROM emulator.
func NewSDPSRom() *SDPSRom { return &SDPSRom{} }

// Out accumulates the stream. data is [reportID][payload].
func (r *SDPSRom) Out(_ uint8, data []byte) error {
	if len(data) < 1 {
		return fmt.Errorf("sdps dummy: empty OUT")
	}
	switch data[0] {
	case 1: // BLTC command-block-wrapper
		r.HasCBW = true
		r.CBW = append([]byte(nil), data[1:]...)
		if len(r.CBW) >= 20 {
			r.CBWXfer = binary.LittleEndian.Uint32(r.CBW[8:])
			r.CBWCdbLen = binary.BigEndian.Uint32(r.CBW[16:])
		}
		return nil
	case 2: // data stream
		payload := data[1:]
		r.ChunkSizes = append(r.ChunkSizes, len(payload))
		r.received = append(r.received, payload...)
		return nil
	default:
		return fmt.Errorf("sdps dummy: unexpected report id %d", data[0])
	}
}

// Received returns the raw accumulated stream (last report includes padding).
func (r *SDPSRom) Received() []byte { return r.received }

// ReceivedTrimmed returns the first n bytes of the stream (drops report-2 pad).
func (r *SDPSRom) ReceivedTrimmed(n int) []byte {
	if n > len(r.received) {
		n = len(r.received)
	}
	return r.received[:n]
}

// CBWSignatureOK reports whether the CBW began with "BLTC".
func (r *SDPSRom) CBWSignatureOK() bool {
	return len(r.CBW) >= 4 && binary.LittleEndian.Uint32(r.CBW[0:]) == 0x43544C42
}
