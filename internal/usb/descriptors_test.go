package usb

import "testing"

// TestParseEndpoints validates descriptor walking against a synthetic blob:
// device descriptor + config + one interface (alt 0) with two endpoints, plus a
// second interface that must be ignored.
func TestParseEndpoints(t *testing.T) {
	blob := []byte{
		// device descriptor (18 bytes, type 1)
		18, 1, 0x00, 0x02, 0, 0, 0, 64,
		0xC9, 0x1F, 0x2F, 0x01, 0, 1, 0, 0, 0, 1,
		// config descriptor (9 bytes, type 2)
		9, 2, 0, 0, 1, 1, 0, 0xC0, 50,
		// interface 0, alt 0, 2 endpoints (9 bytes, type 4)
		9, 4, 0, 0, 2, 0, 0, 0, 0,
		// endpoint 0x01 OUT, interrupt, maxpacket 64 (7 bytes, type 5)
		7, 5, 0x01, 0x03, 64, 0, 1,
		// endpoint 0x81 IN, interrupt, maxpacket 64
		7, 5, 0x81, 0x03, 64, 0, 1,
		// interface 1 (must be ignored)
		9, 4, 1, 0, 1, 0, 0, 0, 0,
		// endpoint 0x02 (belongs to interface 1; must be ignored), maxpacket 512
		7, 5, 0x02, 0x02, 0x00, 0x02, 0,
	}
	eps, err := parseEndpoints(blob)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("got %d endpoints, want 2: %+v", len(eps), eps)
	}
	out, ok := FirstOut(eps)
	if !ok || out != 0x01 {
		t.Fatalf("FirstOut = 0x%02x, ok=%v", out, ok)
	}
	in, ok := FirstIn(eps)
	if !ok || in != 0x81 {
		t.Fatalf("FirstIn = 0x%02x, ok=%v", in, ok)
	}
	if eps[0].Type() != XferInterrupt {
		t.Fatalf("ep0 type = %d, want interrupt", eps[0].Type())
	}
}
