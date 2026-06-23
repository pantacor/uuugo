package sdp

import "encoding/binary"

// IVT / BootData / container constants (sdp.h, rominfo.cpp).
const (
	IvtBarker  = 0x402000D1 // IVT_BARKER_HEADER (v1)
	IvtBarker2 = 0x412000D1 // IVT_BARKER2_HEADER (v2)
	HabTagDCD  = 0xD2       // HAB_TAG_DCD

	ivtHeaderSize = 32
	bootDataSize  = 12

	containerTag     = 0x87
	v2xTag           = 0x82
	containerAlign   = 0x400  // CONTAINER_HDR_ALIGNMENT
	containerAlignV2 = 0x4000 // CONTAINER_HDR_ALIGNMENT_V2

	imgFCBCopy = 0x08
	imgV2X     = 0x0B
)

// IvtHeader mirrors struct IvtHeader (all little-endian, 32 bytes).
type IvtHeader struct {
	Barker         uint32
	ImageStartAddr uint32
	Reserved       uint32
	DCDAddress     uint32
	BootData       uint32
	SelfAddr       uint32
	Reserved2a     uint32
	Reserved2b     uint32
}

func parseIVT(b []byte) IvtHeader {
	return IvtHeader{
		Barker:         binary.LittleEndian.Uint32(b[0:]),
		ImageStartAddr: binary.LittleEndian.Uint32(b[4:]),
		Reserved:       binary.LittleEndian.Uint32(b[8:]),
		DCDAddress:     binary.LittleEndian.Uint32(b[12:]),
		BootData:       binary.LittleEndian.Uint32(b[16:]),
		SelfAddr:       binary.LittleEndian.Uint32(b[20:]),
		Reserved2a:     binary.LittleEndian.Uint32(b[24:]),
		Reserved2b:     binary.LittleEndian.Uint32(b[28:]),
	}
}

// BootData mirrors struct BootData (12 bytes, little-endian).
type BootData struct {
	ImageStartAddr uint32
	ImageSize      uint32
	PluginFlag     uint32
}

func parseBootData(b []byte) BootData {
	return BootData{
		ImageStartAddr: binary.LittleEndian.Uint32(b[0:]),
		ImageSize:      binary.LittleEndian.Uint32(b[4:]),
		PluginFlag:     binary.LittleEndian.Uint32(b[8:]),
	}
}

// SearchIVT scans data from off in 4-byte steps up to limit for an IVT header.
// Returns the parsed header and its offset, or ok=false. Mirrors
// SDPCmdBase::search_ivt_header, including the i.MX8MQ HDMI-firmware skip for
// v2 barkers (PluginFlag & 0xFFFFFFFE != 0 => keep scanning).
func SearchIVT(data []byte, off int, limit int) (IvtHeader, int, bool) {
	if limit > len(data) {
		limit = len(data)
	}
	for ; off+ivtHeaderSize <= limit; off += 4 {
		barker := binary.LittleEndian.Uint32(data[off:])
		if barker == IvtBarker {
			return parseIVT(data[off:]), off, true
		}
		if barker == IvtBarker2 {
			h := parseIVT(data[off:])
			bdOff := off + int(h.BootData) - int(h.SelfAddr)
			if bdOff >= 0 && bdOff+bootDataSize <= len(data) {
				bd := parseBootData(data[bdOff:])
				if bd.PluginFlag&0xFFFFFFFE != 0 {
					continue // skip HDMI firmware
				}
			}
			return h, off, true
		}
	}
	return IvtHeader{}, -1, false
}

// IsIVTBarkerAt reports whether an IVT v1/v2 barker is present at off.
// Mirrors sdps.cpp is_ivt_barker_header.
func IsIVTBarkerAt(data []byte, off int) bool {
	if off < 0 || off+ivtHeaderSize > len(data) {
		return false
	}
	b := binary.LittleEndian.Uint32(data[off:])
	return b == IvtBarker || b == IvtBarker2
}

func roundUp(v, align uint32) uint32 {
	return (v + align - 1) / align * align
}

// flashHeaderMagics are recognized boot-storage flash headers (rominfo.cpp).
var flashHeaderMagics = []uint32{0xc0ffee01, 0x42464346}

// GetFlashHeaderSize returns 0x1000 if a known flash header magic is present at
// one of the probe offsets, else 0. Mirrors GetFlashHeaderSize.
func GetFlashHeaderSize(data []byte, offset int) int {
	probes := []int{0, 0x400, 0x1fc, 0x5fc}
	for _, t := range probes {
		if len(data) < offset+t+4 {
			return 0
		}
		v := binary.LittleEndian.Uint32(data[offset+t:])
		for _, m := range flashHeaderMagics {
			if v == m {
				return 0x1000
			}
		}
	}
	return 0
}

// IsMBR reports whether data has the 0xAA55 MBR signature at offset 510.
func IsMBR(data []byte) bool {
	if len(data) < 512 {
		return false
	}
	return binary.LittleEndian.Uint16(data[510:]) == 0xAA55
}

const scanTermTag = "UUUBURNXXOEUZX7+A-XY5601QQWWZ"

// ScanTerm searches for the UUU burn-terminate tag and returns its position and
// the decoded boot length that follows it. Mirrors ScanTerm in rominfo.cpp.
func ScanTerm(data []byte, limited int) (pos, length int, ok bool) {
	if limited <= 0 || limited > len(data) {
		limited = len(data)
	}
	lim := limited - len(scanTermTag) - 64
	for i := 0; i < lim; i++ {
		if i+len(scanTermTag) <= len(data) && string(data[i:i+len(scanTermTag)]) == scanTermTag {
			// Parse the decimal length that follows the tag (atoll semantics).
			j := i + len(scanTermTag)
			n := 0
			for j < len(data) && data[j] >= '0' && data[j] <= '9' {
				n = n*10 + int(data[j]-'0')
				j++
			}
			return i, n, true
		}
	}
	return 0, 0, false
}

// GetContainerActualSize computes the size of the AHAB container image starting
// at offset, used by SDPS to stream only the real payload. Faithful port of
// GetContainerActualSize (rominfo.cpp). bROMAPI short-circuits to the tail.
func GetContainerActualSize(data []byte, offset int, bROMAPI, skipspl bool) int {
	tail := len(data) - offset
	if bROMAPI {
		return tail
	}
	if offset+4 > len(data) {
		return tail
	}
	// hdr->tag is the 4th byte of rom_container.
	tagAt := func(o int) (byte, bool) {
		if o+4 > len(data) {
			return 0, false
		}
		return data[o+3], true
	}
	t0, ok := tagAt(offset)
	if !ok || t0 != containerTag {
		return tail
	}

	align := containerAlign
	cindex := 1
	version := data[offset] // rom_container.version (first byte)

	if version >= 2 {
		align = containerAlignV2
		if t, ok := tagAt(offset + align); ok && t == v2xTag {
			cindex++
		}
	} else {
		t, ok := tagAt(offset + align)
		if !ok || t != containerTag {
			return tail
		}
		// Check if first container includes a V2X image (bootimg.flags low nibble).
		imgOff := offset + align + romContainerSize
		if imgOff+romBootImgSize <= len(data) {
			flags := binary.LittleEndian.Uint32(data[imgOff+24:]) // rom_bootimg.flags @ +24
			if flags&0xF == imgV2X {
				cindex++
			}
		}
	}

	base := offset + cindex*align
	t, ok := tagAt(base)
	if !ok || t != containerTag {
		return tail
	}
	numImages := int(data[base+11]) // rom_container.num_images @ +11
	if numImages < 1 {
		return tail
	}
	imgOff := base + romContainerSize + romBootImgSize*(numImages-1)
	if imgOff+romBootImgSize > len(data) {
		return tail
	}
	flags := binary.LittleEndian.Uint32(data[imgOff+24:])
	if flags&0xF == imgFCBCopy && !skipspl {
		imgOff -= romBootImgSize // step back one image
		if imgOff < 0 {
			return tail
		}
	}
	imgImgOffset := binary.LittleEndian.Uint32(data[imgOff+0:]) // rom_bootimg.offset @ +0
	imgImgSize := binary.LittleEndian.Uint32(data[imgOff+4:])   // rom_bootimg.size   @ +4

	sz := imgImgSize + imgImgOffset + uint32(cindex*align)
	sz = roundUp(sz, containerAlign)
	if int(sz) > tail {
		return tail
	}
	return int(sz)
}

// rom_container / rom_bootimg sizes (rominfo.cpp, packed).
const (
	romContainerSize = 16  // version,length_l,length_m,tag,flags(4),sw_version(2),fuse_version,num_images,sig_blk_offset(2),reserved(2)
	romBootImgSize   = 128 // offset(4)+size(4)+destination(8)+entry(8)+flags(4)+meta(4)+hash[64]+iv[32]
)
