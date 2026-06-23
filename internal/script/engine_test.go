package script

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/pantacor/uuugo/internal/dummy"
	"github.com/pantacor/uuugo/internal/imgfmt"
	"github.com/pantacor/uuugo/internal/usb"
)

func TestTokenizerQuotes(t *testing.T) {
	s := `boot -f "my file.bin" -ivt 0`
	pos := 0
	want := []string{"boot", "-f", `"my file.bin"`, "-ivt", "0"}
	for _, w := range want {
		got := NextSpaceParam(s, &pos)
		if got != w {
			t.Fatalf("token %q, want %q", got, w)
		}
	}
}

func TestParseLineTimeout(t *testing.T) {
	c := parseLine("SDPS[-t 10000]: boot -f flash.bin")
	if c.Proto != "SDPS:" || c.Sub != "BOOT" {
		t.Fatalf("bad parse: %+v", c)
	}
	if c.Timeout != 10000*time.Millisecond {
		t.Fatalf("timeout = %v, want 10s", c.Timeout)
	}
	if c.Rest != "-f flash.bin" {
		t.Fatalf("rest = %q", c.Rest)
	}
}

func TestBuiltinEmmcSubstitution(t *testing.T) {
	b, err := LookupBuiltin("emmc")
	if err != nil {
		t.Fatal(err)
	}
	if args := b.Args(); len(args) != 2 || args[0] != "_flash.bin" || args[1] != "_image" {
		t.Fatalf("args = %v", args)
	}
	// One positional arg: _image falls back to _flash.bin's value.
	text, err := b.Build([]string{"flash.bin"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "SDP: boot -f flash.bin") {
		t.Fatalf("missing substituted SDP boot line:\n%s", text)
	}
	if !strings.Contains(text, "FB: flash bootloader flash.bin") {
		t.Fatalf("missing substituted FB flash line (fallback):\n%s", text)
	}
}

func TestEngineCFG(t *testing.T) {
	eng := NewEngine(imgfmt.MemResolver{})
	if err := eng.Parse("CFG: FB -vid 0x1234 -pid 0x5678\nFB: getvar all"); err != nil {
		t.Fatal(err)
	}
	if it := eng.Cfg.Find(0x1234, 0x5678, 0); it == nil || it.Protocol != "FB:" {
		t.Fatalf("CFG not applied: %+v", it)
	}
}

func TestEngineSDPSEndToEnd(t *testing.T) {
	img := make([]byte, 1024*4)
	for i := range img {
		img[i] = byte(i)
	}
	eng := NewEngine(imgfmt.MemResolver{"flash.bin": img})
	if err := eng.Parse(`SDPS: boot -f flash.bin`); err != nil {
		t.Fatal(err)
	}
	rom := dummy.NewSDPSRom()
	dev := usb.NewDummy(usb.DeviceInfo{VID: 0x1FC9, PID: 0x012F}, dummy.SDPEndpoints(), rom)
	item := eng.Cfg.Find(0x1FC9, 0x012F, 0x0002) // MX8QXP
	if item == nil {
		t.Fatal("no config item for MX8QXP")
	}
	done, err := eng.RunProtocol(dev, item, "SDPS:")
	if err != nil {
		t.Fatalf("RunProtocol: %v", err)
	}
	if done {
		t.Fatal("unexpected done")
	}
	if !bytes.Equal(rom.Received(), img) {
		t.Fatalf("streamed %d bytes, want %d", len(rom.Received()), len(img))
	}
}

func TestEngineFBFlashEndToEnd(t *testing.T) {
	raw := make([]byte, 8000)
	for i := range raw {
		raw[i] = byte(i * 5)
	}
	eng := NewEngine(imgfmt.MemResolver{"u-boot.img": raw})
	if err := eng.Parse(`FB: flash bootloader u-boot.img`); err != nil {
		t.Fatal(err)
	}
	fbdev := dummy.NewFastbootDev(0x100000)
	dev := usb.NewDummy(usb.DeviceInfo{VID: 0x0525, PID: 0xA4A5}, dummy.FastbootEndpoints(), fbdev)
	item := eng.Cfg.Find(0x0525, 0xA4A5, 0)
	if item == nil {
		t.Fatal("no config item for FB device")
	}
	if _, err := eng.RunProtocol(dev, item, "FB:"); err != nil {
		t.Fatalf("RunProtocol: %v", err)
	}
	if !bytes.Equal(fbdev.Partitions["bootloader"], raw) {
		t.Fatalf("flashed partition mismatch: %d bytes", len(fbdev.Partitions["bootloader"]))
	}
}

// TestEngineRunHotplug drives the full hotplug loop with an injected enumerate/
// open that presents an SDPS (MX8QXP) device. The default-boot script's
// SDPS group ends with "done", so Run should terminate cleanly.
func TestEngineRunHotplug(t *testing.T) {
	img := make([]byte, 2048)
	for i := range img {
		img[i] = byte(i)
	}
	eng := NewEngine(imgfmt.MemResolver{"flash.bin": img})
	if err := eng.Parse(DefaultBootScript("flash.bin")); err != nil {
		t.Fatal(err)
	}

	rom := dummy.NewSDPSRom()
	di := usb.DeviceInfo{VID: 0x1FC9, PID: 0x012F, BCDDevice: 0x0002, Bus: 1, Addr: 5, Path: "1-1"}
	dev := usb.NewDummy(di, dummy.SDPEndpoints(), rom)

	opts := RunOptions{
		PollPeriod:  time.Millisecond,
		WaitTimeout: 2 * time.Second,
		Enumerate:   func() ([]usb.DeviceInfo, error) { return []usb.DeviceInfo{di}, nil },
		Open:        func(usb.DeviceInfo) (usb.Device, error) { return dev, nil },
	}
	if err := eng.Run(opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !bytes.Equal(rom.Received(), img) {
		t.Fatalf("hotplug stream mismatch: %d bytes", len(rom.Received()))
	}
}

func TestDryRunNoDevice(t *testing.T) {
	eng := NewEngine(imgfmt.MemResolver{})
	if err := eng.Parse(DefaultBootScript("flash.bin")); err != nil {
		t.Fatal(err)
	}
	protos := eng.Protocols()
	want := []string{"SDPS:", "SDP:", "SDPU:", "SDPV:"}
	if len(protos) != len(want) {
		t.Fatalf("protocols = %v, want %v", protos, want)
	}
}
