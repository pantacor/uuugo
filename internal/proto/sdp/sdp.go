// Package sdp implements the i.MX Serial Download Protocol (SDP) used by the
// i.MX6/7/8M ROM HID loader, plus the SPL SDPU/SDPV jump variants. It is a
// native port of libuuu's sdp.cpp on top of the hidreport framing layer.
package sdp

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/pantacor/uuugo/internal/proto/hidreport"
	"github.com/pantacor/uuugo/internal/usb"
)

// SDP command codes (sdp.h). All are byte-palindromic so the 2-byte field's
// endianness is irrelevant, but we serialize little-endian to match the C
// struct's in-memory layout.
const (
	cmdReadMem     = 0x0101
	cmdWriteMem    = 0x0202
	cmdWriteFile   = 0x0404
	cmdErrorStatus = 0x0505
	cmdDCDWrite    = 0x0A0A
	cmdJumpAddr    = 0x0B0B
	cmdSkipDCD     = 0x0C0C
)

// ACK and HAB status values (sdp.h). These are compared against the native
// little-endian interpretation of the 4 bytes following the report-ID byte.
const (
	ackWrite  = 0x128A8A12 // ROM_WRITE_ACK
	ackStatus = 0x88888888 // ROM_STATUS_ACK
	ackOK     = 0x900DD009 // ROM_OK_ACK

	habEnabled  = 0x12343412
	habDisabled = 0x56787856

	maxDownloadPerCmd = 0x200000 // default WR_FILE window
)

// command is the 16-byte SDP HID command report (SDPCmd). addr/count/data are
// big-endian on the wire (the C code EndianSwap()s them into a packed struct).
type command struct {
	cmd    uint16
	addr   uint32
	format uint8
	count  uint32
	data   uint32
}

func (c command) marshal() []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint16(b[0:], c.cmd)
	binary.BigEndian.PutUint32(b[2:], c.addr)
	b[6] = c.format
	binary.BigEndian.PutUint32(b[7:], c.count)
	binary.BigEndian.PutUint32(b[11:], c.data)
	// b[15] reserved
	return b
}

// decodeCommand parses a 16-byte report (for the dummy ROM / tests).
func decodeCommand(b []byte) command {
	return command{
		cmd:    binary.LittleEndian.Uint16(b[0:]),
		addr:   binary.BigEndian.Uint32(b[2:]),
		format: b[6],
		count:  binary.BigEndian.Uint32(b[7:]),
		data:   binary.BigEndian.Uint32(b[11:]),
	}
}

// SDP drives one device over the HID SDP protocol.
type SDP struct {
	r   *hidreport.Report
	rom *ROMInfo
}

// New builds an SDP driver for dev using the given ROM info.
func New(dev usb.Device, rom *ROMInfo, timeout time.Duration) *SDP {
	opts := []hidreport.Option{}
	if timeout > 0 {
		opts = append(opts, hidreport.WithTimeout(timeout))
	}
	return &SDP{r: hidreport.New(dev, opts...), rom: rom}
}

// getStatus reads one IN report and returns the native-LE uint32 at offset 1.
func (s *SDP) getStatus() (uint32, error) {
	buf := make([]byte, 65)
	n, err := s.r.Read(buf)
	if err != nil {
		return 0, err
	}
	if n < 5 {
		return 0, fmt.Errorf("sdp: HID report too small (%d)", n)
	}
	return binary.LittleEndian.Uint32(buf[1:5]), nil
}

func (s *SDP) habType() error {
	st, err := s.getStatus()
	if err != nil {
		return err
	}
	if st == habEnabled || st == habDisabled {
		return nil
	}
	return fmt.Errorf("sdp: unknown HAB type 0x%08x", st)
}

// checkAck reads the HAB report then the status report and verifies the ACK.
func (s *SDP) checkAck(ack uint32) error {
	if err := s.habType(); err != nil {
		return err
	}
	st, err := s.getStatus()
	if err != nil {
		return err
	}
	if st != ack {
		return fmt.Errorf("sdp: status mismatch got 0x%08x want 0x%08x", st, ack)
	}
	return nil
}

func (s *SDP) sendCmd(c command) error { return s.r.Write(c.marshal(), hidreport.ReportCommand) }
func (s *SDP) sendData(p []byte) error { return s.r.Write(p, hidreport.ReportDataOut) }

// Dcd parses the IVT, extracts the DCD blob and writes it via DCD_WRITE.
// dcdAddr=0 uses the ROM's free address. Mirrors SDPDcdCmd::run.
func (s *SDP) Dcd(img []byte, dcdAddr uint32) error {
	h, off, ok := SearchIVT(img, 0, len(img))
	if !ok {
		return nil // no IVT => nothing to do (matches upstream return 0)
	}
	if h.DCDAddress == 0 {
		return nil
	}
	dcdOff := off + int(h.DCDAddress) - int(h.SelfAddr)
	if dcdOff < 0 || dcdOff+3 > len(img) {
		return fmt.Errorf("sdp: DCD offset out of range")
	}
	if img[dcdOff] != HabTagDCD {
		return fmt.Errorf("sdp: DCD TAG mismatch (0x%02x)", img[dcdOff])
	}
	size := int(img[dcdOff+1])<<8 | int(img[dcdOff+2])
	if dcdOff+size > len(img) {
		return fmt.Errorf("sdp: DCD size out of range")
	}
	addr := dcdAddr
	if addr == 0 {
		addr = s.rom.FreeAddr
	}
	if err := s.sendCmd(command{cmd: cmdDCDWrite, addr: addr, count: uint32(size)}); err != nil {
		return err
	}
	if err := s.sendData(img[dcdOff : dcdOff+size]); err != nil {
		return err
	}
	return s.checkAck(ackWrite)
}

// writeChunked sends a buffer to addr via WR_FILE, splitting into windows of
// maxDownloadPerCmd unless the ROM disables per-transfer limits.
func (s *SDP) writeChunked(buf []byte, addr uint32, validate bool) error {
	max := maxDownloadPerCmd
	if s.rom != nil && s.rom.Flags&RomHIDSDPNoMaxPerTrans != 0 {
		max = len(buf)
	}
	if max <= 0 {
		max = len(buf)
	}
	if max <= 0 {
		return nil
	}
	for i := 0; i < len(buf); i += max {
		sz := len(buf) - i
		if sz > max {
			sz = max
		}
		if err := s.sendCmd(command{cmd: cmdWriteFile, addr: addr + uint32(i), count: uint32(sz)}); err != nil {
			return err
		}
		if err := s.sendData(buf[i : i+sz]); err != nil {
			return err
		}
		if validate {
			if err := s.checkAck(ackStatus); err != nil {
				return err
			}
		}
	}
	return nil
}

// findIVT resolves the ivtIndex-th IVT header (SDPWriteCmd/-ivt N semantics).
func findIVT(img []byte, ivtIndex int) (IvtHeader, int, error) {
	h, off, ok := SearchIVT(img, 0, len(img))
	if !ok {
		return IvtHeader{}, 0, fmt.Errorf("sdp: cannot find valid IVT header")
	}
	for i := 0; i < ivtIndex; i++ {
		off += ivtHeaderSize
		h, off, ok = SearchIVT(img, off, len(img))
		if !ok {
			return IvtHeader{}, 0, fmt.Errorf("sdp: cannot find IVT header #%d", i+1)
		}
	}
	return h, off, nil
}

// WriteOptions controls Write. Ivt < 0 selects the raw-offset path; Ivt >= 0
// selects the IVT-index path. Mirrors SDPWriteCmd's parameters.
type WriteOptions struct {
	Ivt         int    // -1 => no IVT (use Offset/Addr)
	Offset      int    // -offset
	Addr        uint32 // -addr (raw path download address)
	SkipSPL     bool   // -skipspl (auto-scan u-boot position)
	SkipFhdr    bool   // -skipfhdr
	Scanterm    bool   // -scanterm
	ScanLimited int    // -scanlimited (0 => whole)
}

// Write loads (part of) an image to the device via WR_FILE. Faithful port of
// SDPWriteCmd::run covering the -ivt, -offset, -skipfhdr, -scanterm and
// -skipspl paths.
func (s *SDP) Write(img []byte, opt WriteOptions) error {
	if opt.Ivt >= 0 {
		h, off, err := findIVT(img, opt.Ivt)
		if err != nil {
			return err
		}
		bdOff := off + int(h.BootData) - int(h.SelfAddr)
		if bdOff < 0 || bdOff+bootDataSize > len(img) {
			return fmt.Errorf("sdp: BootData out of range")
		}
		bd := parseBootData(img[bdOff:])
		size := int(bd.ImageSize) - (int(h.SelfAddr) - int(bd.ImageStartAddr))
		if size > len(img)-off {
			size = len(img) - off
		}
		if size <= 0 {
			return fmt.Errorf("sdp: computed image size <= 0")
		}
		return s.writeChunked(img[off:off+size], h.SelfAddr, true)
	}

	// Raw-offset path.
	offset := opt.Offset
	size := len(img)
	if opt.SkipFhdr {
		offset += GetFlashHeaderSize(img, offset)
	}
	if opt.Scanterm && IsMBR(img) {
		pos, length, ok := ScanTerm(img, opt.ScanLimited)
		if !ok || length == 0 {
			return fmt.Errorf("sdp: .wic has no terminate tag after bootloader")
		}
		offset = pos - length
		if offset < 0 {
			return fmt.Errorf("sdp: .wic boot length is wrong")
		}
		size = pos
	}
	if opt.SkipSPL {
		if s.rom == nil || s.rom.Flags&RomAutoScanUbootPos == 0 {
			return fmt.Errorf("sdp: SPL doesn't support auto scan uboot position")
		}
		newOff, err := skipSPLOffset(img, offset, s.rom.Flags&RomHIDROMAPI != 0)
		if err != nil {
			return err
		}
		offset = newOff
		if offset >= len(img) {
			return fmt.Errorf("sdp: unknown image type, can't use skipspl")
		}
	}
	if offset < 0 || offset > size || offset >= len(img) {
		return fmt.Errorf("sdp: bad write offset %d", offset)
	}
	return s.writeChunked(img[offset:size], opt.Addr, true)
}

// skipSPLOffset computes the file offset of u-boot proper past the SPL, for the
// -skipspl path (SDPWriteCmd::run lines 473-501).
func skipSPLOffset(img []byte, offset int, romapi bool) (int, error) {
	off := offset
	if h, foundOff, ok := SearchIVT(img, off, min(len(img), offset+0x100000)); ok {
		if h.BootData != 0 {
			bdOff := foundOff + int(h.BootData) - int(h.SelfAddr)
			if bdOff < 0 || bdOff+bootDataSize > len(img) {
				return 0, fmt.Errorf("sdp: skipspl BootData out of range")
			}
			bd := parseBootData(img[bdOff:])
			return foundOff + int(bd.ImageSize) - (int(h.SelfAddr) - int(bd.ImageStartAddr)), nil
		}
		return foundOff, nil
	}
	return offset + GetContainerActualSize(img, offset, romapi, true), nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// SkipDcd issues SKIP_DCD_HEADER. Mirrors SDPSkipDCDCmd::run.
func (s *SDP) SkipDcd() error {
	if err := s.sendCmd(command{cmd: cmdSkipDCD}); err != nil {
		return err
	}
	return s.checkAck(ackOK)
}

// Jump issues JUMP_ADDR. For SPL ROMs it jumps to 0; otherwise it resolves the
// IVT, optionally clears the DCD (or issues SKIP_DCD), and jumps to SelfAddr.
// The post-jump ACK is best-effort (the device resets/re-enumerates) — its result
// is discarded, but the read also lets the device commit the jump before the
// caller closes it (closing the instant after JUMP aborts the boot).
func (s *SDP) Jump(img []byte, ivtIndex int, clearDcd bool) error {
	if s.rom != nil && s.rom.Flags&RomSPLJump != 0 {
		if err := s.sendCmd(command{cmd: cmdJumpAddr, addr: 0}); err != nil {
			return err
		}
		_ = s.checkAck(ackOK)
		return nil
	}
	h, off, err := findIVT(img, ivtIndex)
	if err != nil {
		return err
	}
	if s.rom != nil && s.rom.Flags&RomHIDSkipDCD != 0 && !clearDcd {
		if err := s.SkipDcd(); err != nil {
			return err
		}
	} else {
		// Clear DCD: send a full-package copy of the IVT with DCDAddress zeroed.
		pkg := s.r.OutPackageSize()
		ivt := make([]byte, pkg)
		sz := len(img) - off
		if sz > pkg {
			sz = pkg
		}
		copy(ivt, img[off:off+sz])
		binary.LittleEndian.PutUint32(ivt[12:], 0) // IvtHeader.DCDAddress = 0
		if err := s.writeChunked(ivt, h.SelfAddr, true); err != nil {
			return err
		}
	}
	if err := s.sendCmd(command{cmd: cmdJumpAddr, addr: h.SelfAddr}); err != nil {
		return err
	}
	_ = s.checkAck(ackOK)
	return nil
}

// BootOptions controls Boot.
type BootOptions struct {
	NoJump   bool
	ClearDCD bool
	DcdAddr  uint32
}

// Boot runs the standard SDP boot sequence: DCD, write -ivt 0, jump -ivt 0.
// Mirrors SDPBootCmd::run (without the barebox two-stage path).
func (s *SDP) Boot(img []byte, opt BootOptions) error {
	if err := s.Dcd(img, opt.DcdAddr); err != nil {
		return err
	}
	if err := s.Write(img, WriteOptions{Ivt: 0}); err != nil {
		return err
	}
	if !opt.NoJump {
		if err := s.Jump(img, 0, opt.ClearDCD); err != nil {
			return err
		}
	}
	return nil
}
