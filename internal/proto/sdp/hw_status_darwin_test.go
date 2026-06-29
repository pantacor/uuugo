//go:build darwin && hwtest

// On-hardware, READ-ONLY transport check for the macOS IOKit backend against a
// real i.MX SDP ROM. It issues the SDP ERROR_STATUS query (the HAB type + error
// status that uuu reads at the start of every operation): it writes nothing to
// the device and never jumps, so it is safe to run on a board sitting in
// serial-download/recovery mode.
//
// End-to-end it exercises: Open (+ HID seize), the OUT command report (control
// SET_REPORT or interrupt-OUT), and the interrupt-IN status reads — i.e. both
// ControlTransfer (DeviceRequestTO) and BulkTransfer (ReadPipeTO).
//
// HID claiming needs root, so build then run under sudo:
//
//	go test -tags hwtest -c -o /tmp/sdp.test ./internal/proto/sdp
//	sudo /tmp/sdp.test -test.run TestSDPErrorStatusHW -test.v
package sdp

import (
	"strings"
	"testing"
	"time"

	"github.com/pantacor/uuugo/internal/config"
	"github.com/pantacor/uuugo/internal/usb"
)

func TestSDPErrorStatusHW(t *testing.T) {
	devs, err := usb.Enumerate()
	if err != nil {
		t.Fatalf("Enumerate: %v", err)
	}
	cfg := config.New()
	var target *usb.DeviceInfo
	var item *config.Item
	for i := range devs {
		if it := cfg.Find(devs[i].VID, devs[i].PID, devs[i].BCDDevice); it != nil &&
			strings.HasPrefix(it.Protocol, "SDP") {
			target, item = &devs[i], it
			break
		}
	}
	if target == nil {
		t.Skip("no SDP i.MX device attached")
	}
	t.Logf("opening %s — %s%s", target.String(), item.Protocol, item.Chip)

	dev, err := usb.Open(*target)
	if err != nil {
		t.Fatalf("Open: %v\n(HID claim needs root — run the test binary under sudo)", err)
	}
	defer dev.Close()

	for _, e := range dev.Endpoints() {
		t.Logf("endpoint 0x%02x type=%d maxpkt=%d", e.Address, e.Type(), e.MaxPacketSize)
	}

	s := New(dev, SearchROMInfo(item.Chip), 2*time.Second)

	// ERROR_STATUS round-trip: send the command, then read HAB type + status.
	if err := s.sendCmd(command{cmd: cmdErrorStatus}); err != nil {
		t.Fatalf("sendCmd(ERROR_STATUS): %v", err)
	}
	hab, err := s.getStatus()
	if err != nil {
		t.Fatalf("read HAB type: %v", err)
	}
	st, err := s.getStatus()
	if err != nil {
		t.Fatalf("read status: %v", err)
	}

	habStr := "UNKNOWN — transport likely returning garbage"
	switch hab {
	case habEnabled:
		habStr = "HAB enabled (secure/closed)"
	case habDisabled:
		habStr = "HAB disabled (open)"
	}
	t.Logf("HAB type = 0x%08x (%s)", hab, habStr)
	t.Logf("status   = 0x%08x", st)
	if hab != habEnabled && hab != habDisabled {
		t.Fatalf("unexpected HAB type 0x%08x", hab)
	}
	t.Log("SDP transport OK — open/seize + control + interrupt-IN all working")
}
