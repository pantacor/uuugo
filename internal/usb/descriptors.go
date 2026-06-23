package usb

import "errors"

// USB standard descriptor types.
const (
	descDevice    = 1
	descConfig    = 2
	descInterface = 4
	descEndpoint  = 5
)

// parseEndpoints walks a raw descriptor blob (device descriptor followed by the
// active configuration's descriptors, as produced by reading a usbfs node) and
// returns the endpoints of the first interface / alt setting 0 — the exact
// subset libuuu uses (config->interface[0].altsetting[0]).
func parseEndpoints(buf []byte) ([]EndpointInfo, error) {
	var eps []EndpointInfo
	seenInterface := false
	curAlt := uint8(0)

	for i := 0; i+2 <= len(buf); {
		l := int(buf[i])
		t := buf[i+1]
		if l < 2 || i+l > len(buf) {
			break
		}
		switch t {
		case descInterface:
			if l >= 9 {
				curAlt = buf[i+3] // bAlternateSetting
			}
			if seenInterface {
				// Reached a second interface descriptor; for alt 0 of the
				// first interface we are done.
				if curAlt == 0 {
					return eps, nil
				}
			} else if curAlt == 0 {
				seenInterface = true
			}
		case descEndpoint:
			if seenInterface && curAlt == 0 && l >= 7 {
				eps = append(eps, EndpointInfo{
					Address:       buf[i+2],
					Attributes:    buf[i+3],
					MaxPacketSize: int(buf[i+4]) | int(buf[i+5])<<8,
				})
			}
		}
		i += l
	}
	if !seenInterface {
		return nil, errors.New("usb: no interface descriptor found")
	}
	return eps, nil
}
