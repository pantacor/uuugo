//go:build linux

package usb

import "testing"

// TestIoctlNumbers verifies the _IOC-encoded request numbers match the known
// Linux usbfs constants. Because the encoding embeds the struct size, these
// also validate that the Go struct layouts match the kernel ABI (amd64/arm64
// LP64) — a key safety net since the real usbfs path can't run without hardware.
func TestIoctlNumbers(t *testing.T) {
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"USBDEVFS_CONTROL", usbdevfsControl, 0xC0185500},
		{"USBDEVFS_BULK", usbdevfsBulk, 0xC0185502},
		{"USBDEVFS_CLAIMINTERFACE", usbdevfsClaimInterface, 0x8004550F},
		{"USBDEVFS_RELEASEINTERFACE", usbdevfsReleaseIface, 0x80045510},
		{"USBDEVFS_DISCONNECT_CLAIM", usbdevfsDisconnectClaim, 0xC108551B},
		{"USBDEVFS_CLEAR_HALT", usbdevfsClearHalt, 0x80045515},
		{"USBDEVFS_RESET", usbdevfsReset, 0x00005514},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = 0x%08X, want 0x%08X", c.name, c.got, c.want)
		}
	}
}

func TestStructSizes(t *testing.T) {
	if got := int(usbdevfsControl >> 16 & 0x3FFF); got != 24 {
		t.Errorf("ctrltransfer size encoded = %d, want 24", got)
	}
	if got := int(usbdevfsBulk >> 16 & 0x3FFF); got != 24 {
		t.Errorf("bulktransfer size encoded = %d, want 24", got)
	}
	if got := int(usbdevfsDisconnectClaim >> 16 & 0x3FFF); got != 264 {
		t.Errorf("disconnectclaim size encoded = %d, want 264", got)
	}
}
