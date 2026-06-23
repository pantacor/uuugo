package dummy

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"github.com/pantacor/uuugo/internal/usb"
)

// sparse chunk types (mirror sparse_format.h).
const (
	fbSparseMagic       = 0xed26ff3a
	fbChunkTypeRaw      = 0xCAC1
	fbChunkTypeFill     = 0xCAC2
	fbChunkTypeDontCare = 0xCAC3
	fbChunkTypeCRC32    = 0xCAC4
)

// FastbootDev emulates a USB fastboot device. It reassembles flashed images
// (unsparsing as needed) so tests can verify a round-trip.
type FastbootDev struct {
	usb.BaseEmulator

	MaxDownload int
	Vars        map[string]string
	Partitions  map[string][]byte // reassembled raw partition images
	Commands    []string          // every command string received

	respQueue  [][]byte
	expectData int
	dlbuf      []byte
}

// NewFastbootDev builds a fastboot device with the given max-download-size.
func NewFastbootDev(maxDownload int) *FastbootDev {
	d := &FastbootDev{
		MaxDownload: maxDownload,
		Vars:        map[string]string{},
		Partitions:  map[string][]byte{},
	}
	d.Vars["max-download-size"] = fmt.Sprintf("0x%08x", maxDownload)
	return d
}

// FastbootEndpoints are the bulk endpoints a fastboot device exposes.
func FastbootEndpoints() []usb.EndpointInfo {
	return []usb.EndpointInfo{
		{Address: 0x01, Attributes: usb.XferBulk, MaxPacketSize: 512},
		{Address: 0x81, Attributes: usb.XferBulk, MaxPacketSize: 512},
	}
}

func (d *FastbootDev) reply(s string) { d.respQueue = append(d.respQueue, []byte(s)) }

// Out receives either raw download data or a command string.
func (d *FastbootDev) Out(_ uint8, data []byte) error {
	if d.expectData > 0 {
		n := len(data)
		if n > d.expectData {
			n = d.expectData
		}
		d.dlbuf = append(d.dlbuf, data[:n]...)
		d.expectData -= n
		if d.expectData == 0 {
			d.reply("OKAY")
		}
		return nil
	}
	cmd := string(data)
	d.Commands = append(d.Commands, cmd)
	return d.handleCommand(cmd)
}

func (d *FastbootDev) handleCommand(cmd string) error {
	switch {
	case strings.HasPrefix(cmd, "getvar:"):
		name := cmd[len("getvar:"):]
		val := d.Vars[name]
		d.reply("OKAY" + val)
	case strings.HasPrefix(cmd, "download:"):
		szStr := cmd[len("download:"):]
		sz, err := strconv.ParseUint(strings.TrimSpace(szStr), 16, 64)
		if err != nil {
			d.reply("FAILbad download size")
			return nil
		}
		d.expectData = int(sz)
		d.dlbuf = nil
		d.reply(fmt.Sprintf("DATA%08x", sz))
	case strings.HasPrefix(cmd, "flash:"):
		part := cmd[len("flash:"):]
		if err := d.applyFlash(part, d.dlbuf); err != nil {
			d.reply("FAIL" + err.Error())
			return nil
		}
		d.reply("OKAY")
	case strings.HasPrefix(cmd, "erase:"):
		part := cmd[len("erase:"):]
		d.Partitions[part] = nil
		d.reply("OKAY")
	default:
		// Generic commands (reboot:, ucmd:, oem ..., etc.) succeed.
		d.reply("OKAY")
	}
	return nil
}

// applyFlash writes data into the partition, unsparsing if needed.
func (d *FastbootDev) applyFlash(part string, data []byte) error {
	if len(data) >= 4 && binary.LittleEndian.Uint32(data[0:]) == fbSparseMagic {
		return d.applySparse(part, data)
	}
	// Plain image: overwrite the partition.
	d.Partitions[part] = append([]byte(nil), data...)
	return nil
}

// applySparse unsparses a sub-image onto the partition at block offsets. Called
// once per flash sub-image; offsets are cumulative within each sub-image and
// the DONT_CARE-prefix re-anchors to the absolute block position.
func (d *FastbootDev) applySparse(part string, sp []byte) error {
	if len(sp) < 28 {
		return fmt.Errorf("short sparse header")
	}
	blkSz := int(binary.LittleEndian.Uint32(sp[12:]))
	totalChunks := int(binary.LittleEndian.Uint32(sp[20:]))
	fileHdrSz := int(binary.LittleEndian.Uint16(sp[8:]))
	if blkSz == 0 {
		return fmt.Errorf("sparse blk_sz 0")
	}
	buf := d.Partitions[part]
	offBlk := 0
	pos := fileHdrSz
	for c := 0; c < totalChunks; c++ {
		if pos+12 > len(sp) {
			return fmt.Errorf("sparse chunk header overruns")
		}
		ctype := binary.LittleEndian.Uint16(sp[pos:])
		csz := int(binary.LittleEndian.Uint32(sp[pos+4:]))
		totalSz := int(binary.LittleEndian.Uint32(sp[pos+8:]))
		dataPos := pos + 12
		switch ctype {
		case fbChunkTypeRaw:
			n := csz * blkSz
			if dataPos+n > len(sp) {
				return fmt.Errorf("sparse raw data overruns")
			}
			buf = writeAt(buf, offBlk*blkSz, sp[dataPos:dataPos+n])
			offBlk += csz
		case fbChunkTypeFill:
			if dataPos+4 > len(sp) {
				return fmt.Errorf("sparse fill overruns")
			}
			fill := sp[dataPos : dataPos+4]
			n := csz * blkSz
			region := make([]byte, n)
			for i := 0; i < n; i++ {
				region[i] = fill[i%4]
			}
			buf = writeAt(buf, offBlk*blkSz, region)
			offBlk += csz
		case fbChunkTypeDontCare:
			offBlk += csz
		case fbChunkTypeCRC32:
			// ignore
		default:
			return fmt.Errorf("unknown sparse chunk type 0x%x", ctype)
		}
		pos += totalSz
	}
	d.Partitions[part] = buf
	return nil
}

// writeAt writes src into dst at off, growing dst with zeros as needed.
func writeAt(dst []byte, off int, src []byte) []byte {
	end := off + len(src)
	if end > len(dst) {
		grown := make([]byte, end)
		copy(grown, dst)
		dst = grown
	}
	copy(dst[off:end], src)
	return dst
}

// In returns the next queued response frame.
func (d *FastbootDev) In(_ uint8, buf []byte) (int, error) {
	if len(d.respQueue) == 0 {
		return 0, fmt.Errorf("fastboot dummy: no queued response")
	}
	resp := d.respQueue[0]
	d.respQueue = d.respQueue[1:]
	return copy(buf, resp), nil
}
