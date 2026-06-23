package sdps

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/pantacor/uuugo/internal/dummy"
	"github.com/pantacor/uuugo/internal/proto/sdp"
	"github.com/pantacor/uuugo/internal/usb"
)

func newSDPSDevice(rom *dummy.SDPSRom) usb.Device {
	return usb.NewDummy(usb.DeviceInfo{VID: 0x1FC9, PID: 0x012F}, dummy.SDPEndpoints(), rom)
}

func fillPattern(b []byte) {
	for i := range b {
		b[i] = byte((i*13 + 7) & 0xff)
	}
}

// buildTwoContainer builds a v1 AHAB image: container A @0, container B @0x400
// whose single bootimg has offset=0x1000 size=0x2000, giving an actual size of
// 0x2000+0x1000+0x400 = 0x3400.
func buildTwoContainer(total int) []byte {
	img := make([]byte, total)
	fillPattern(img)
	// container A @ 0
	img[0] = 0    // version (<2 => v1 path)
	img[3] = 0x87 // tag
	img[11] = 1   // num_images
	// container B @ 0x400
	base := 0x400
	img[base+0] = 0
	img[base+3] = 0x87
	img[base+11] = 1
	// bootimg @ base+16
	bi := base + 16
	binary.LittleEndian.PutUint32(img[bi+0:], 0x1000) // offset
	binary.LittleEndian.PutUint32(img[bi+4:], 0x2000) // size
	binary.LittleEndian.PutUint32(img[bi+24:], 0)     // flags
	return img
}

func TestBuildCBW(t *testing.T) {
	cbw := buildCBW(0x3400)
	if len(cbw) != cbwSize {
		t.Fatalf("CBW size %d want %d", len(cbw), cbwSize)
	}
	if binary.LittleEndian.Uint32(cbw[0:]) != cbwSignatureBLTC {
		t.Fatalf("bad signature %x", cbw[0:4])
	}
	if binary.LittleEndian.Uint32(cbw[4:]) != 1 {
		t.Fatalf("bad tag")
	}
	if binary.LittleEndian.Uint32(cbw[8:]) != 0x3400 { // XferLength LE
		t.Fatalf("bad XferLength")
	}
	if cbw[12] != cbwHostToDevice {
		t.Fatalf("bad flags")
	}
	if cbw[15] != bltcDownloadFW {
		t.Fatalf("bad Cdb.Command")
	}
	if binary.BigEndian.Uint32(cbw[16:]) != 0x3400 { // Cdb.Length BE
		t.Fatalf("bad Cdb.Length")
	}
}

func TestSDPSMX8QXP(t *testing.T) {
	// MX8QXP: NO_CMD, 1024 chunk, container sizing (not ROMAPI).
	img := buildTwoContainer(0x4000)
	rom := dummy.NewSDPSRom()
	dev := newSDPSDevice(rom)
	rominfo := sdp.SearchROMInfo("MX8QXP")
	s := New(dev, rominfo, time.Second)
	if err := s.Boot(img, 0); err != nil {
		t.Fatalf("Boot: %v", err)
	}
	if rom.HasCBW {
		t.Fatal("MX8QXP is NO_CMD; expected no BLTC CBW")
	}
	const wantSz = 0x3400
	for i, cs := range rom.ChunkSizes {
		if cs != 1024 {
			t.Fatalf("chunk %d size %d, want 1024", i, cs)
		}
	}
	if got := rom.ReceivedTrimmed(wantSz); !bytes.Equal(got, img[:wantSz]) {
		t.Fatalf("streamed data mismatch (%d bytes)", len(got))
	}
	if len(rom.Received()) != wantSz {
		t.Fatalf("streamed %d bytes, want %d", len(rom.Received()), wantSz)
	}
}

func TestSDPSMX815(t *testing.T) {
	// MX815: EP1 + 1020 chunk + ROMAPI (sz = whole image), NO_CMD.
	img := make([]byte, 1020*5)
	fillPattern(img)
	rom := dummy.NewSDPSRom()
	dev := newSDPSDevice(rom)
	rominfo := sdp.SearchROMInfo("MX815")
	s := New(dev, rominfo, time.Second)
	if err := s.Boot(img, 0); err != nil {
		t.Fatalf("Boot: %v", err)
	}
	if rom.HasCBW {
		t.Fatal("MX815 is NO_CMD; expected no BLTC CBW")
	}
	if len(rom.ChunkSizes) != 5 {
		t.Fatalf("got %d chunks, want 5", len(rom.ChunkSizes))
	}
	for i, cs := range rom.ChunkSizes {
		if cs != 1020 {
			t.Fatalf("chunk %d size %d, want 1020 (PACK_SIZE_1020)", i, cs)
		}
	}
	if !bytes.Equal(rom.Received(), img) {
		t.Fatalf("ROMAPI stream mismatch")
	}
}

func TestSDPSContainerSize(t *testing.T) {
	img := buildTwoContainer(0x4000)
	got := sdp.GetContainerActualSize(img, 0, false, false)
	if got != 0x3400 {
		t.Fatalf("GetContainerActualSize = 0x%x, want 0x3400", got)
	}
	// ROMAPI short-circuits to the tail.
	if got := sdp.GetContainerActualSize(img, 0, true, false); got != len(img) {
		t.Fatalf("ROMAPI size = 0x%x, want 0x%x", got, len(img))
	}
}
