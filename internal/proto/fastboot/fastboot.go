// Package fastboot implements the USB Android fastboot protocol as used by
// libuuu (fastboot.cpp), including the sparse-image re-chunking that splits a
// large image into download-sized sub-images. It runs on bulk endpoints via a
// usb.Device.
package fastboot

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pantacor/uuugo/internal/notify"
	"github.com/pantacor/uuugo/internal/usb"
)

const (
	defaultTimeout = 2000 * time.Millisecond
	flashTimeout   = 10000 * time.Millisecond
	maxPerRequest  = 0x100000  // 1 MiB bulk chunk
	sparseLimit    = 0x1000000 // 16 MiB cap for sparse files
)

// FastBoot drives one device over the fastboot bulk protocol.
type FastBoot struct {
	dev     usb.Device
	outEP   uint8
	inEP    uint8
	timeout time.Duration
	// Info accumulates INFO (and OKAY/FAIL tail) text from the last Transport.
	Info string
}

// New builds a FastBoot driver, discovering the bulk OUT/IN endpoints.
func New(dev usb.Device, timeout time.Duration) (*FastBoot, error) {
	out, ok := usb.FirstOut(dev.Endpoints())
	if !ok {
		return nil, fmt.Errorf("fastboot: no OUT endpoint")
	}
	in, ok := usb.FirstIn(dev.Endpoints())
	if !ok {
		return nil, fmt.Errorf("fastboot: no IN endpoint")
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &FastBoot{dev: dev, outEP: out, inEP: in, timeout: timeout}, nil
}

func (fb *FastBoot) bulkWrite(data []byte) error {
	for i := 0; i < len(data); i += maxPerRequest {
		end := i + maxPerRequest
		if end > len(data) {
			end = len(data)
		}
		if _, err := fb.dev.BulkTransfer(fb.outEP, data[i:end], fb.timeout); err != nil {
			return err
		}
	}
	if len(data) == 0 {
		// A zero-length command still needs to go out.
		if _, err := fb.dev.BulkTransfer(fb.outEP, nil, fb.timeout); err != nil {
			return err
		}
	}
	return nil
}

func (fb *FastBoot) bulkRead(buf []byte) (int, error) {
	return fb.dev.BulkTransfer(fb.inEP, buf, fb.timeout)
}

// Transport runs one fastboot command. If recv is non-nil, a DATA phase is read
// into *recv (upload); otherwise payload is sent during a DATA phase
// (download). Faithful port of FastBoot::Transport, including appending the
// OKAY/FAIL frame body to Info before the loop terminates.
func (fb *FastBoot) Transport(cmd string, payload []byte, recv *[]byte) error {
	if err := fb.bulkWrite([]byte(cmd)); err != nil {
		return err
	}
	var prefix string
	for prefix != "OKAY" && prefix != "FAIL" {
		buf := make([]byte, 65)
		n, err := fb.bulkRead(buf[:64])
		if err != nil {
			return err
		}
		if n > 64 {
			n = 64
		}
		if n < 0 {
			n = 0
		}
		prefix = ""
		if n >= 4 {
			prefix = string(buf[:4])
		}
		if prefix == "DATA" {
			szStr := strings.TrimRight(string(buf[4:n]), "\x00")
			sz64, perr := strconv.ParseUint(strings.TrimSpace(szStr), 16, 64)
			if perr != nil {
				return fmt.Errorf("fastboot: bad DATA size %q: %w", szStr, perr)
			}
			sz := int(sz64)
			if recv != nil {
				out := make([]byte, sz)
				got := 0
				for got < sz {
					r, rerr := fb.bulkRead(out[got:])
					if rerr != nil {
						return fmt.Errorf("fastboot: error on DATA read: %w", rerr)
					}
					if r <= 0 {
						break
					}
					got += r
				}
				*recv = out[:got]
			} else {
				if sz > len(payload) {
					sz = len(payload)
				}
				if err := fb.bulkWrite(payload[:sz]); err != nil {
					return err
				}
			}
			continue
		}
		// OKAY / FAIL / INFO (or anything else): append the body to Info. This
		// is also how getvar's value (in the OKAY tail) is captured.
		msg := ""
		if n > 4 {
			msg = string(buf[4:n])
		}
		fb.Info += msg
		if prefix == "INFO" || (prefix != "OKAY" && prefix != "FAIL") {
			notify.Info(0, msg)
		}
	}
	if prefix == "OKAY" {
		return nil
	}
	return fmt.Errorf("fastboot: %s", fb.Info)
}

// GetVar issues getvar:<name> and returns the accumulated Info value.
func (fb *FastBoot) GetVar(name string) (string, error) {
	fb.Info = ""
	if err := fb.Transport("getvar:"+name, nil, nil); err != nil {
		return "", err
	}
	return fb.Info, nil
}

// Command runs a generic fastboot command (cmd + separator + arg), matching
// FBCmd::run. Used for reboot/continue/erase/ucmd/acmd/oem/etc.
func (fb *FastBoot) Command(cmd string, separator byte, arg string) error {
	fb.Info = ""
	return fb.Transport(cmd+string(separator)+arg, nil, nil)
}

// ucpChunk is the per-command payload size for the FBK ucp protocol
// (FBCopy::m_Maxsize_pre_cmd in libuuu).
const ucpChunk = 0x4000

// Download sends a file into the device's download buffer (fastboot "download:"),
// without flashing it. Mirrors FBDownload::run; used by "FB: download -f <file>".
func (fb *FastBoot) Download(data []byte) error {
	fb.Info = ""
	return fb.Transport(fmt.Sprintf("download:%08x", len(data)), data, nil)
}

// Copy uploads localData to remote path target on the running mfg system, the
// download half of uuu's "FBK: ucp <local> t:<target>" (FBCopy::run): WOpen the
// target then stream it in donwload:-sized chunks. The misspelled "donwload"
// command matches the FBK protocol verbatim. srcName is used to complete the path
// if WOpen reports the target is a directory.
func (fb *FastBoot) Copy(localData []byte, srcName, target string) error {
	fb.Info = ""
	if err := fb.Transport("WOpen:"+target, nil, nil); err != nil {
		return err
	}
	if fb.Info == "DIR" {
		target = strings.TrimRight(target, "/") + "/" + filepath.Base(srcName)
		fb.Info = ""
		if err := fb.Transport("WOpen:"+target, nil, nil); err != nil {
			return err
		}
	}
	for i := 0; i < len(localData); i += ucpChunk {
		end := i + ucpChunk
		if end > len(localData) {
			end = len(localData)
		}
		fb.Info = ""
		if err := fb.Transport(fmt.Sprintf("donwload:%08X", end-i), localData[i:end], nil); err != nil {
			fb.Transport("Close", nil, nil)
			return fmt.Errorf("ucp %s: %w", srcName, err)
		}
	}
	return nil
}

// flashChunk does download:%08x + flash:<partition> for one sub-image.
func (fb *FastBoot) flashChunk(partition string, data []byte) error {
	fb.Info = ""
	if err := fb.Transport(fmt.Sprintf("download:%08x", len(data)), data, nil); err != nil {
		return err
	}
	return fb.Transport("flash:"+partition, nil, nil)
}

// Flash flashes data to a partition, splitting sparse images that exceed max.
// maxDownload is the device's max-download-size (0 => use sparseLimit).
// Mirrors FBFlashCmd::run (core path, no -raw2sparse / FFU / bmap / scanterm).
func (fb *FastBoot) Flash(partition string, data []byte, maxDownload int) error {
	max := maxDownload
	if max <= 0 {
		max = sparseLimit
	}
	if IsSparse(data) && max > sparseLimit {
		max = sparseLimit
	}
	if len(data) <= max {
		return fb.flashChunk(partition, data)
	}
	if !IsSparse(data) {
		return fmt.Errorf("fastboot: image larger than max-download-size and not a sparse file")
	}
	return fb.flashSparseSplit(partition, data, max)
}

// flashSparseSplit re-chunks a sparse image into <=max sub-images, inserting
// DONT_CARE chunks to preserve block offsets. Faithful port of the splitting
// loop in FBFlashCmd::run.
func (fb *FastBoot) flashSparseSplit(partition string, in []byte, max int) error {
	if len(in) < sparseHeaderSize {
		return fmt.Errorf("fastboot: truncated sparse header")
	}
	hdr := parseSparseHeader(in)
	if hdr.Magic != sparseMagic {
		return fmt.Errorf("fastboot: sparse magic mismatch")
	}
	if hdr.BlkSz == 0 {
		return fmt.Errorf("fastboot: sparse blk_sz is 0")
	}
	sf := newSparseBuilder()
	sf.initHeader(hdr.BlkSz, max/int(hdr.BlkSz))
	var startblock uint32
	pos := int(hdr.FileHdrSz)

	for nblk := 0; nblk < int(hdr.TotalChunks) && pos <= len(in); nblk++ {
		if pos+chunkHeaderSize > len(in) {
			break
		}
		ch := parseChunkHeader(in[pos:])
		oldpos := pos
		pos += int(ch.TotalSz)
		if pos > len(in) {
			return fmt.Errorf("fastboot: sparse chunk exceeds file")
		}
		chunkBytes := in[oldpos:pos]
		var pdata []byte
		if len(chunkBytes) > chunkHeaderSize {
			pdata = chunkBytes[chunkHeaderSize:]
		}

		sz := sf.pushChunk(ch.ChunkType, ch.ChunkSz, ch.TotalSz, pdata)
		switch {
		case sz == int(ch.TotalSz)-chunkHeaderSize:
			// Full chunk fit.
			startblock += ch.ChunkSz
		case sz == 0:
			// Didn't fit at all: flush, start a new sub-image with a DONT_CARE
			// covering everything so far, and retry this chunk.
			if err := fb.flashChunk(partition, sf.data); err != nil {
				return err
			}
			sf.initHeader(hdr.BlkSz, max/int(hdr.BlkSz))
			sf.pushChunk(chunkTypeDontCare, startblock, chunkHeaderSize, nil)
			pos = oldpos
			nblk--
		default:
			// Partial RAW chunk fit; spill the remainder across sub-images.
			off := sz + chunkHeaderSize
			startblock += uint32(sz) / hdr.BlkSz
			for {
				if err := fb.flashChunk(partition, sf.data); err != nil {
					return err
				}
				sf.initHeader(hdr.BlkSz, max/int(hdr.BlkSz))
				sf.pushChunk(chunkTypeDontCare, startblock, chunkHeaderSize, nil)
				sz = sf.pushRawData(chunkBytes[off:])
				off += sz
				startblock += uint32(sz) / hdr.BlkSz
				if off+oldpos >= pos {
					break
				}
			}
		}
	}

	// Send the final sub-image.
	return fb.flashChunk(partition, sf.data)
}

// ParseDownloadSize parses a fastboot getvar size value ("0x..." hex or
// decimal). Mirrors str_to_uint32 on the max-download-size value.
func ParseDownloadSize(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseUint(s, 0, 64); err == nil { // auto-detects 0x
		return int(n)
	}
	if n, err := strconv.ParseUint(s, 16, 64); err == nil {
		return int(n)
	}
	return 0
}
