package sdp

// ROM info flags (rominfo.h). These drive per-chip behavior in SDP/SDPS.
const (
	RomHID                 = 0x1
	RomHIDMX23             = 0x2
	RomHIDMX50             = 0x4
	RomHIDMX6              = 0x8
	RomHIDSkipDCD          = 0x10
	RomHIDMX8Multi         = 0x20
	RomHIDMX8Stream        = 0x40
	RomHIDUIDString        = 0x80
	RomHIDNoCmd            = 0x400
	RomSPLJump             = 0x800
	RomHIDEP1              = 0x1000
	RomHIDPackSize1020     = 0x2000
	RomHIDSDPNoMaxPerTrans = 0x4000
	RomAutoScanUbootPos    = 0x8000
	RomHIDROMAPI           = 0x10000
	RomNeedBareboxFull     = 0x20000
)

// ROMInfo describes a chip's ROM loader characteristics (rominfo.cpp g_RomInfo).
type ROMInfo struct {
	Name      string
	FreeAddr  uint32
	Flags     uint32
	SerialIdx int
}

// romTable is the built-in ROM info table, verbatim from rominfo.cpp.
var romTable = []ROMInfo{
	{"MX6Q", 0x00910000, RomHID | RomHIDMX6, 0},
	{"MX6D", 0x00910000, RomHID | RomHIDMX6, 0},
	{"MX6SL", 0x00910000, RomHID | RomHIDMX6, 0},
	{"MX7D", 0x00911000, RomHID | RomHIDMX6 | RomHIDSkipDCD, 0},
	{"MX6UL", 0x00910000, RomHID | RomHIDMX6 | RomHIDSkipDCD, 0},
	{"MX6ULL", 0x00910000, RomHID | RomHIDMX6 | RomHIDSkipDCD, 0},
	{"MX6SLL", 0x00910000, RomHID | RomHIDMX6 | RomHIDSkipDCD, 0},
	{"MX8MQ", 0x00910000, RomHID | RomHIDMX6 | RomHIDSkipDCD | RomNeedBareboxFull, 4},
	{"MX7ULP", 0x2f018000, RomHID | RomHIDMX6 | RomHIDSkipDCD, 0},
	{"MXRT106X", 0x1000, RomHID | RomHIDMX6 | RomHIDSkipDCD, 0},
	{"MX8QXP", 0x0, RomHID | RomHIDNoCmd | RomHIDUIDString, 4},
	{"MX28", 0x0, RomHID, 0},
	{"MX815", 0x0, RomHID | RomHIDNoCmd | RomHIDUIDString | RomHIDEP1 | RomHIDPackSize1020 | RomHIDROMAPI, 4},
	{"MX95", 0x0, RomHID | RomHIDNoCmd | RomHIDUIDString | RomHIDEP1 | RomHIDPackSize1020, 4},
	{"SPL", 0x0, RomHID | RomHIDMX6 | RomSPLJump | RomHIDSDPNoMaxPerTrans, 0},
	{"SPL1", 0x0, RomHID | RomHIDMX6 | RomSPLJump | RomHIDSDPNoMaxPerTrans | RomAutoScanUbootPos, 0},
}

// SearchROMInfo returns the ROM info for a chip name, or nil.
func SearchROMInfo(name string) *ROMInfo {
	for i := range romTable {
		if romTable[i].Name == name {
			return &romTable[i]
		}
	}
	return nil
}

// SearchROMInfoFor resolves chip then compatible name (search_rom_info(ConfigItem)).
func SearchROMInfoFor(chip, compatible string) *ROMInfo {
	if r := SearchROMInfo(chip); r != nil {
		return r
	}
	return SearchROMInfo(compatible)
}
