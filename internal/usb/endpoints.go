package usb

// FirstOut returns the address of the first OUT endpoint (addr>0 and bit 7
// clear). libuuu's HIDTrans/BulkTrans pick endpoints this way; we classify
// each endpoint individually rather than reproducing the upstream m_EPs[0]
// quirk.
func FirstOut(eps []EndpointInfo) (uint8, bool) {
	for _, e := range eps {
		if e.Address > 0 && e.Address&0x80 == 0 {
			return e.Address, true
		}
	}
	return 0, false
}

// FirstIn returns the address of the first IN endpoint (bit 7 set).
func FirstIn(eps []EndpointInfo) (uint8, bool) {
	for _, e := range eps {
		if e.Address&0x80 != 0 {
			return e.Address, true
		}
	}
	return 0, false
}

// MaxPacket returns the wMaxPacketSize for an endpoint address, or def.
func MaxPacket(eps []EndpointInfo, addr uint8, def int) int {
	for _, e := range eps {
		if e.Address == addr {
			return e.MaxPacketSize
		}
	}
	return def
}
