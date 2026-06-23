package sdp

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/pantacor/uuugo/internal/dummy"
	"github.com/pantacor/uuugo/internal/usb"
)

// buildIMXImage builds a synthetic i.MX boot image with an IVT v1 at offset 0,
// BootData at 0x80, and a DCD at 0x100.
func buildIMXImage(selfAddr uint32, size int) []byte {
	img := make([]byte, size)
	// IVT header @ 0
	binary.LittleEndian.PutUint32(img[0:], IvtBarker)
	binary.LittleEndian.PutUint32(img[4:], selfAddr+0x1000) // entry
	binary.LittleEndian.PutUint32(img[8:], 0)
	binary.LittleEndian.PutUint32(img[12:], selfAddr+0x100) // DCDAddress
	binary.LittleEndian.PutUint32(img[16:], selfAddr+0x80)  // BootData ptr
	binary.LittleEndian.PutUint32(img[20:], selfAddr)       // SelfAddr
	// BootData @ 0x80
	binary.LittleEndian.PutUint32(img[0x80:], selfAddr)     // ImageStartAddr
	binary.LittleEndian.PutUint32(img[0x84:], uint32(size)) // ImageSize
	binary.LittleEndian.PutUint32(img[0x88:], 0)            // PluginFlag
	// DCD @ 0x100, tag 0xD2, size 0x30
	img[0x100] = HabTagDCD
	img[0x101] = 0x00
	img[0x102] = 0x30
	img[0x103] = 0x41
	for i := 0x130; i < size; i++ {
		img[i] = byte(i * 7)
	}
	return img
}

func newSDPDevice(rom *dummy.SDPRom) usb.Device {
	info := usb.DeviceInfo{VID: 0x15A2, PID: 0x0076}
	return usb.NewDummy(info, dummy.SDPEndpoints(), rom)
}

func TestCommandMarshal(t *testing.T) {
	// WR_FILE addr=0x10000000 count=0x2000: addr/count are big-endian.
	c := command{cmd: cmdWriteFile, addr: 0x10000000, count: 0x2000}
	got := c.marshal()
	want := []byte{
		0x04, 0x04, // cmd LE
		0x10, 0x00, 0x00, 0x00, // addr BE
		0x00,                   // format
		0x00, 0x00, 0x20, 0x00, // count BE
		0x00, 0x00, 0x00, 0x00, // data BE
		0x00, // reserved
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("marshal mismatch:\n got %x\nwant %x", got, want)
	}
	if rt := decodeCommand(got); rt.cmd != cmdWriteFile || rt.addr != 0x10000000 || rt.count != 0x2000 {
		t.Fatalf("decode round-trip failed: %+v", rt)
	}
}

func TestSearchIVT(t *testing.T) {
	selfAddr := uint32(0x10000000)
	img := buildIMXImage(selfAddr, 0x2000)
	h, off, ok := SearchIVT(img, 0, len(img))
	if !ok || off != 0 {
		t.Fatalf("IVT not found at 0: ok=%v off=%d", ok, off)
	}
	if h.SelfAddr != selfAddr || h.Barker != IvtBarker {
		t.Fatalf("bad IVT: %+v", h)
	}
}

func TestSDPBoot(t *testing.T) {
	selfAddr := uint32(0x10000000)
	img := buildIMXImage(selfAddr, 0x2000)

	rom := dummy.NewSDPRom()
	dev := newSDPDevice(rom)
	rominfo := SearchROMInfo("MX7D") // has SKIP_DCD flag -> clean jump
	if rominfo == nil {
		t.Fatal("MX7D rom info missing")
	}
	s := New(dev, rominfo, time.Second)

	if err := s.Boot(img, BootOptions{}); err != nil {
		t.Fatalf("Boot: %v", err)
	}

	// DCD blob captured == img[0x100:0x130].
	if !bytes.Equal(rom.DCD, img[0x100:0x130]) {
		t.Fatalf("DCD mismatch: got %x", rom.DCD)
	}
	// Image written to SelfAddr == whole image.
	got, ok := rom.WriteAt(selfAddr)
	if !ok {
		t.Fatalf("no write at 0x%08x", selfAddr)
	}
	if !bytes.Equal(got, img) {
		t.Fatalf("written image mismatch: got %d bytes want %d", len(got), len(img))
	}
	// Jump to SelfAddr.
	if !rom.Jumped || rom.JumpAddr != selfAddr {
		t.Fatalf("jump mismatch: jumped=%v addr=0x%08x", rom.Jumped, rom.JumpAddr)
	}
	// Command sequence: DCD_WRITE, WR_FILE, SKIP_DCD, JUMP_ADDR.
	wantCmds := []uint16{cmdDCDWrite, cmdWriteFile, cmdSkipDCD, cmdJumpAddr}
	if len(rom.Commands) != len(wantCmds) {
		t.Fatalf("got %d commands, want %d: %+v", len(rom.Commands), len(wantCmds), rom.Commands)
	}
	for i, w := range wantCmds {
		if rom.Commands[i].Cmd != w {
			t.Fatalf("command %d = 0x%04x, want 0x%04x", i, rom.Commands[i].Cmd, w)
		}
	}
	// WR_FILE command had addr=SelfAddr, count=size (validates BE decode).
	wf := rom.Commands[1]
	if wf.Addr != selfAddr || wf.Count != uint32(len(img)) {
		t.Fatalf("WR_FILE cmd addr=0x%08x count=0x%x", wf.Addr, wf.Count)
	}
	// DCD command addr == ROM free_addr (MX7D = 0x00911000).
	if rom.Commands[0].Addr != rominfo.FreeAddr {
		t.Fatalf("DCD addr=0x%08x want 0x%08x", rom.Commands[0].Addr, rominfo.FreeAddr)
	}
}

func TestSDPBootHABMismatchFails(t *testing.T) {
	img := buildIMXImage(0x10000000, 0x2000)
	rom := dummy.NewSDPRom()
	rom.SetHAB(0xDEADBEEF) // invalid HAB -> habType should fail
	dev := newSDPDevice(rom)
	s := New(dev, SearchROMInfo("MX7D"), time.Second)
	if err := s.Boot(img, BootOptions{}); err == nil {
		t.Fatal("expected Boot to fail on bad HAB type")
	}
}
