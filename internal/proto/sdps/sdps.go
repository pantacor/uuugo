// Package sdps implements the SDPS streaming protocol used by the i.MX8/8M/8X/
// 93/95 ROM loaders (the common "uuu flash.bin" case). It is a native port of
// libuuu's sdps.cpp. SDPS rides the same HID report framing as SDP: an optional
// BLTC command-block-wrapper on report ID 1, then the whole image streamed on
// report ID 2.
package sdps

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/pantacor/uuugo/internal/proto/hidreport"
	"github.com/pantacor/uuugo/internal/proto/sdp"
	"github.com/pantacor/uuugo/internal/usb"
)

// BLTC command-block-wrapper constants (sdps.cpp).
const (
	cbwSignatureBLTC = 0x43544C42 // "BLTC" little-endian
	bltcDownloadFW   = 2          // CDBHIDDOWNLOAD.Command
	cbwHostToDevice  = 0x00       // Flags
	cbwSize          = 31         // packed _ST_HID_CBW size
)

// buildCBW marshals the 31-byte BLTC command wrapper for a download of length
// bytes. XferLength is little-endian; Cdb.Length is big-endian (EndianSwap).
func buildCBW(length uint32) []byte {
	b := make([]byte, cbwSize)
	binary.LittleEndian.PutUint32(b[0:], cbwSignatureBLTC) // Signature
	binary.LittleEndian.PutUint32(b[4:], 1)                // Tag (++from 0)
	binary.LittleEndian.PutUint32(b[8:], length)           // XferLength
	b[12] = cbwHostToDevice                                // Flags
	// b[13:15] reserved
	b[15] = bltcDownloadFW                     // Cdb.Command
	binary.BigEndian.PutUint32(b[16:], length) // Cdb.Length (EndianSwap)
	// b[20:31] reserved
	return b
}

// SDPS drives one device over the SDPS streaming protocol.
type SDPS struct {
	r   *hidreport.Report
	rom *sdp.ROMInfo
}

// New builds an SDPS driver. ROM_INFO_HID_EP1 forces the OUT endpoint to 1.
func New(dev usb.Device, rom *sdp.ROMInfo, timeout time.Duration) *SDPS {
	var opts []hidreport.Option
	if rom.Flags&sdp.RomHIDEP1 != 0 {
		opts = append(opts, hidreport.WithOutEndpoint(1))
	}
	if timeout > 0 {
		opts = append(opts, hidreport.WithTimeout(timeout))
	}
	return &SDPS{r: hidreport.New(dev, opts...), rom: rom}
}

// Boot streams the image starting at offset to the ROM. Mirrors SDPSCmd::run
// (core path: no scanterm/skipfhdr, which the caller may pre-apply to offset).
func (s *SDPS) Boot(img []byte, offset int) error {
	// Detect barebox binaries whose IVT lives 32 KiB in.
	if !sdp.IsIVTBarkerAt(img, offset) && sdp.IsIVTBarkerAt(img, offset+0x8000) {
		offset += 0x8000
	}
	if offset >= len(img) {
		return fmt.Errorf("sdps: offset %d beyond image size %d", offset, len(img))
	}

	romapi := s.rom.Flags&sdp.RomHIDROMAPI != 0
	sz := sdp.GetContainerActualSize(img, offset, romapi, false)
	if offset+sz > len(img) {
		sz = len(img) - offset
	}

	if s.rom.Flags&sdp.RomHIDNoCmd == 0 {
		if err := s.r.Write(buildCBW(uint32(sz)), hidreport.ReportCommand); err != nil {
			return err
		}
	}

	if s.rom.Flags&sdp.RomHIDPackSize1020 != 0 {
		s.r.SetOutPackageSize(1020)
	}

	return s.r.Write(img[offset:offset+sz], hidreport.ReportDataOut)
}
