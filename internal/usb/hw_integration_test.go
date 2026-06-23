//go:build linux && hwtest

// This integration test exercises the REAL usbfs Device path (Open, descriptor
// read, claim, endpoint discovery) against actual hardware. It is gated behind
// the `hwtest` build tag and skips unless a device with a known i.MX/fastboot
// VID is attached, so it never runs in normal CI.
//
// Run with a board in serial-download or fastboot mode:
//
//	go test -tags hwtest -run TestRealDeviceOpen ./internal/usb -v
//
// For a fully self-contained real-USB test (no silicon), load the kernel's
// dummy_hcd + raw_gadget modules and run a gadget that presents the SDPS/
// fastboot descriptors; uuugo then enumerates and drives it through usbfs.
// That harness needs CAP_SYS_ADMIN and the modules, so it is documented in the
// README rather than run here.
package usb

import "testing"

// knownVIDs are the vendor IDs uuugo cares about (Freescale, NXP, the SPL
// gadget, Barebox, and common fastboot vendors).
var knownVIDs = map[uint16]bool{
	0x15A2: true, // Freescale
	0x1FC9: true, // NXP
	0x0525: true, // NetChip / SPL gadget
	0x3016: true, // Barebox
	0x18D1: true, // Google (fastboot)
	0x0483: true, // ST
}

func TestRealDeviceOpen(t *testing.T) {
	devs, err := Enumerate()
	if err != nil {
		t.Fatalf("Enumerate: %v", err)
	}
	var target *DeviceInfo
	for i := range devs {
		if knownVIDs[devs[i].VID] {
			target = &devs[i]
			break
		}
	}
	if target == nil {
		t.Skip("no known i.MX/fastboot device attached")
	}
	t.Logf("opening %s (node %s)", target.String(), target.DevNode)

	dev, err := Open(*target)
	if err != nil {
		t.Fatalf("Open %s: %v", target.DevNode, err)
	}
	defer dev.Close()

	eps := dev.Endpoints()
	if len(eps) == 0 {
		t.Fatal("no endpoints discovered")
	}
	for _, e := range eps {
		t.Logf("endpoint 0x%02x type=%d maxpacket=%d", e.Address, e.Type(), e.MaxPacketSize)
	}
	if _, ok := FirstOut(eps); !ok {
		t.Error("no OUT endpoint")
	}
}
