// Package config holds the built-in VID/PID/bcdDevice -> protocol/chip table
// that maps an attached USB device to the protocol uuu should speak. It is a
// faithful port of libuuu's config.cpp Config table and find().
package config

import "strings"

// Vendor IDs used by the built-in table.
const (
	FSLVID = 0x15A2 // Freescale
	NXPVID = 0x1FC9 // NXP
	BDVID  = 0x3016 // Barebox default
)

// Item maps a USB device (matched by vid/pid and a bcdDevice range) to a
// protocol prefix ("SDPS:", "SDP:", "FB:", ...) and a chip name used to look up
// ROM info. Compatible is a fallback chip name.
type Item struct {
	Protocol   string
	Chip       string
	Compatible string
	VID        uint16
	PID        uint16
	BcdMin     uint16
	BcdMax     uint16
}

// item is a small constructor mirroring the C++ ConfigItem ctor defaults
// (verLow=0, verUp=0xFFFF).
func item(proto, chip, compat string, vid, pid uint16, bcd ...uint16) Item {
	it := Item{Protocol: proto, Chip: chip, Compatible: compat, VID: vid, PID: pid, BcdMin: 0, BcdMax: 0xFFFF}
	if len(bcd) >= 1 {
		it.BcdMin = bcd[0]
	}
	if len(bcd) >= 2 {
		it.BcdMax = bcd[1]
	}
	return it
}

// builtin is the table in the exact order of config.cpp (order matters: the
// first matching row wins, and several rows overlap on vid/pid disambiguated
// only by bcd range).
func builtin() []Item {
	return []Item{
		item("SDPS:", "MX8QXP", "", NXPVID, 0x012F, 0x0002),
		item("SDPS:", "MX8QM", "MX8QXP", NXPVID, 0x0129, 0x0002),
		item("SDPS:", "MX8DXL", "MX8QXP", NXPVID, 0x0147),
		item("SDPS:", "MX28", "", FSLVID, 0x004f),
		item("SDPS:", "MX815", "", NXPVID, 0x013E),
		item("SDPS:", "MX865", "MX815", NXPVID, 0x0146),
		item("SDPS:", "MX8ULP", "MX815", NXPVID, 0x014A),
		item("SDPS:", "MX8ULP", "MX815", NXPVID, 0x014B),
		item("SDPS:", "MX93", "MX815", NXPVID, 0x014E),
		item("SDPS:", "MX91", "MX815", NXPVID, 0x0159),
		item("SDPS:", "MX95", "", NXPVID, 0x015D),
		item("SDPS:", "MX95", "", NXPVID, 0x015C),
		item("SDPS:", "MX943", "MX95", NXPVID, 0x0027),
		item("SDPS:", "MX952", "MX95", NXPVID, 0x0028),
		item("SDP:", "MX7D", "", FSLVID, 0x0076),
		item("SDP:", "MX6Q", "", FSLVID, 0x0054),
		item("SDP:", "MX6D", "MX6Q", FSLVID, 0x0061),
		item("SDP:", "MX6SL", "MX6Q", FSLVID, 0x0063),
		item("SDP:", "MX6SX", "MX6Q", FSLVID, 0x0071),
		item("SDP:", "MX6UL", "MX7D", FSLVID, 0x007D),
		item("SDP:", "MX6ULL", "MX7D", FSLVID, 0x0080),
		item("SDP:", "MX6SLL", "MX7D", NXPVID, 0x0128),
		item("SDP:", "MX7ULP", "", NXPVID, 0x0126),
		item("SDP:", "MXRT106X", "", NXPVID, 0x0135),
		item("SDP:", "MX8MM", "MX8MQ", NXPVID, 0x0134),
		item("SDP:", "MX8MQ", "MX8MQ", NXPVID, 0x012B),
		item("SDPU:", "SPL", "SPL", 0x0525, 0xB4A4, 0, 0x04FF),
		item("SDPV:", "SPL1", "SPL", 0x0525, 0xB4A4, 0x0500, 0x9998),
		item("SDPV:", "SPL1", "SPL", NXPVID, 0x0151, 0x0500, 0x9998),
		item("SDPU:", "SPL", "SPL", 0x0525, 0xB4A4, 0x9999, 0x9999), // old i.MX8 MQEVK bcd 9999
		item("SDPU:", "SPL", "SPL", BDVID, 0x1001, 0, 0x04FF),
		item("SDPV:", "SPL1", "SPL", BDVID, 0x1001, 0x0500, 0x9998),
		item("FBK:", "", "", 0x066F, 0x9AFE),
		item("FBK:", "", "", 0x066F, 0x9BFF),
		item("FBK:", "", "", NXPVID, 0x0153),
		item("FB:", "", "", 0x0525, 0xA4A5),
		item("FB:", "", "", 0x18D1, 0x0D02),
		item("FB:", "", "", BDVID, 0x0001),
		item("FB:", "", "", NXPVID, 0x0152),
		item("FB:", "", "", 0x0483, 0x0afb),
		item("FB:", "", "", 0x1d6b, 0x0104),
	}
}

// Config is the mutable device-match table. CFG: directives in a script mutate
// it (upsert by vid/pid/bcdMax).
type Config struct {
	items []Item
}

// New returns a Config seeded with the built-in table.
func New() *Config {
	return &Config{items: builtin()}
}

// Items returns the table (read-only use).
func (c *Config) Items() []Item { return c.items }

// Find returns the first item matching vid/pid whose bcd range contains ver, or
// nil. Mirrors Config::find.
func (c *Config) Find(vid, pid, ver uint16) *Item {
	for i := range c.items {
		it := &c.items[i]
		if vid == it.VID && pid == it.PID && ver >= it.BcdMin && ver <= it.BcdMax {
			return it
		}
	}
	return nil
}

// Upsert applies a CFG: directive: if an existing row matches (vid,pid,bcdMax)
// it is replaced, otherwise the item is appended. Mirrors CfgCmd::run, which
// finds by (vid,pid,bcdMax) and overwrites or pushes.
func (c *Config) Upsert(it Item) {
	// Normalize the protocol to end with ':' so it matches the table form
	// (fixes the upstream quirk where CFG stored the protocol without ':').
	if it.Protocol != "" && !strings.HasSuffix(it.Protocol, ":") {
		it.Protocol += ":"
	}
	for i := range c.items {
		ex := &c.items[i]
		if ex.VID == it.VID && ex.PID == it.PID && ver_in(it.BcdMax, ex) {
			c.items[i] = it
			return
		}
	}
	c.items = append(c.items, it)
}

func ver_in(ver uint16, it *Item) bool {
	return ver >= it.BcdMin && ver <= it.BcdMax
}
