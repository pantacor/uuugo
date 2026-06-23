package config

import "testing"

func TestFindBasic(t *testing.T) {
	c := New()
	cases := []struct {
		vid, pid, bcd uint16
		proto, chip   string
	}{
		{0x1FC9, 0x012F, 0x0002, "SDPS:", "MX8QXP"},
		{0x15A2, 0x0076, 0x0000, "SDP:", "MX7D"},
		{0x1FC9, 0x012B, 0x0001, "SDP:", "MX8MQ"},
		{0x0525, 0xA4A5, 0x0000, "FB:", ""},
	}
	for _, c2 := range cases {
		it := c.Find(c2.vid, c2.pid, c2.bcd)
		if it == nil {
			t.Fatalf("no match for %04x:%04x", c2.vid, c2.pid)
		}
		if it.Protocol != c2.proto || it.Chip != c2.chip {
			t.Fatalf("%04x:%04x -> %s/%s, want %s/%s", c2.vid, c2.pid, it.Protocol, it.Chip, c2.proto, c2.chip)
		}
	}
}

func TestSPLBcdRangeCarve(t *testing.T) {
	c := New()
	// 0x0525:0xB4A4 disambiguated purely by bcdDevice range.
	cases := []struct {
		bcd   uint16
		proto string
		chip  string
	}{
		{0x0000, "SDPU:", "SPL"},  // 0..0x04FF
		{0x04FF, "SDPU:", "SPL"},  // boundary
		{0x0500, "SDPV:", "SPL1"}, // 0x0500..0x9998
		{0x9998, "SDPV:", "SPL1"}, // boundary
		{0x9999, "SDPU:", "SPL"},  // old MQEVK
	}
	for _, tc := range cases {
		it := c.Find(0x0525, 0xB4A4, tc.bcd)
		if it == nil {
			t.Fatalf("no match for bcd 0x%04x", tc.bcd)
		}
		if it.Protocol != tc.proto || it.Chip != tc.chip {
			t.Fatalf("bcd 0x%04x -> %s/%s, want %s/%s", tc.bcd, it.Protocol, it.Chip, tc.proto, tc.chip)
		}
	}
}

func TestFindNoMatch(t *testing.T) {
	c := New()
	if it := c.Find(0xDEAD, 0xBEEF, 0); it != nil {
		t.Fatalf("unexpected match: %+v", it)
	}
}

func TestUpsertCFG(t *testing.T) {
	c := New()
	before := len(c.Items())
	// New device.
	c.Upsert(Item{Protocol: "FB", VID: 0x1234, PID: 0x5678, BcdMax: 0xFFFF})
	if len(c.Items()) != before+1 {
		t.Fatalf("Upsert did not append")
	}
	it := c.Find(0x1234, 0x5678, 0)
	if it == nil || it.Protocol != "FB:" { // normalized to add ':'
		t.Fatalf("CFG upsert/normalize failed: %+v", it)
	}
}
