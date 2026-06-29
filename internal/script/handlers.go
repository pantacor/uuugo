package script

import (
	"fmt"
	"strings"
	"time"

	"github.com/pantacor/uuugo/internal/config"
	"github.com/pantacor/uuugo/internal/proto/fastboot"
	"github.com/pantacor/uuugo/internal/proto/sdp"
	"github.com/pantacor/uuugo/internal/proto/sdps"
	"github.com/pantacor/uuugo/internal/usb"
)

func (e *Engine) romFor(item *config.Item) (*sdp.ROMInfo, error) {
	rom := sdp.SearchROMInfoFor(item.Chip, item.Compatible)
	if rom == nil {
		return nil, fmt.Errorf("no ROM info for chip %q/%q", item.Chip, item.Compatible)
	}
	return rom, nil
}

// cmdSDPS handles "SDPS: boot -f <file> [-offset N] [-skipfhdr] [-scanterm]".
func (e *Engine) cmdSDPS(dev usb.Device, item *config.Item, c Command) error {
	if c.Sub != "BOOT" {
		return fmt.Errorf("SDPS: unsupported subcommand %q", c.Sub)
	}
	fa := parseFlags(c.Rest, map[string]bool{"-f": true, "-offset": true, "-scanlimited": true})
	file := fa.str("-f")
	if file == "" {
		return fmt.Errorf("SDPS: boot missing -f")
	}
	img, err := e.Files.Get(file)
	if err != nil {
		return err
	}
	rom, err := e.romFor(item)
	if err != nil {
		return err
	}
	offset := 0
	if v, ok := fa.uint("-offset"); ok {
		offset = int(v)
	}
	if fa.has("-skipfhdr") {
		offset += sdp.GetFlashHeaderSize(img, offset)
	}
	if fa.has("-scanterm") && sdp.IsMBR(img) {
		scanLim := 0
		if v, ok := fa.uint("-scanlimited"); ok {
			scanLim = int(v)
		}
		pos, length, ok := sdp.ScanTerm(img, scanLim)
		if !ok || length == 0 {
			return fmt.Errorf("SDPS: .wic has no terminate tag after bootloader")
		}
		off := pos - length
		if off < 0 {
			return fmt.Errorf("SDPS: .wic boot length is wrong")
		}
		offset = off
		img = img[:pos]
	}
	s := sdps.New(dev, rom, e.timeoutOr(c, time.Second))
	return s.Boot(img, offset)
}

// cmdSDP handles SDP/SDPU/SDPV boot/write/jump/dcd/skipdcd.
func (e *Engine) cmdSDP(dev usb.Device, item *config.Item, c Command) error {
	rom, err := e.romFor(item)
	if err != nil {
		return err
	}
	s := sdp.New(dev, rom, e.timeoutOr(c, time.Second))
	vf := map[string]bool{"-f": true, "-ivt": true, "-offset": true, "-addr": true, "-dcdaddr": true, "-scanlimited": true}
	fa := parseFlags(c.Rest, vf)

	loadFile := func() ([]byte, error) {
		file := fa.str("-f")
		if file == "" {
			return nil, fmt.Errorf("%s %s missing -f", c.Proto, c.Sub)
		}
		return e.Files.Get(file)
	}

	switch c.Sub {
	case "BOOT":
		img, err := loadFile()
		if err != nil {
			return err
		}
		opt := sdp.BootOptions{NoJump: fa.has("-nojump"), ClearDCD: fa.has("-cleardcd")}
		if v, ok := fa.uint("-dcdaddr"); ok {
			opt.DcdAddr = uint32(v)
		}
		return s.Boot(img, opt)

	case "WRITE":
		img, err := loadFile()
		if err != nil {
			return err
		}
		opt := sdp.WriteOptions{Ivt: -1, SkipSPL: fa.has("-skipspl"), SkipFhdr: fa.has("-skipfhdr"), Scanterm: fa.has("-scanterm")}
		if v, ok := fa.uint("-ivt"); ok {
			opt.Ivt = int(v)
		}
		if v, ok := fa.uint("-offset"); ok {
			opt.Offset = int(v)
		}
		if v, ok := fa.uint("-addr"); ok {
			opt.Addr = uint32(v)
		}
		if v, ok := fa.uint("-scanlimited"); ok {
			opt.ScanLimited = int(v)
		}
		return s.Write(img, opt)

	case "JUMP":
		// SPL ROMs jump without a file.
		var img []byte
		if rom.Flags&sdp.RomSPLJump == 0 {
			img, err = loadFile()
			if err != nil {
				return err
			}
		}
		ivt := 0
		if v, ok := fa.uint("-ivt"); ok {
			ivt = int(v)
		}
		return s.Jump(img, ivt, fa.has("-cleardcd"))

	case "DCD":
		img, err := loadFile()
		if err != nil {
			return err
		}
		var dcdAddr uint32
		if v, ok := fa.uint("-dcdaddr"); ok {
			dcdAddr = uint32(v)
		}
		return s.Dcd(img, dcdAddr)

	case "SKIPDCD":
		return s.SkipDcd()
	}
	return fmt.Errorf("%s unsupported subcommand %q", c.Proto, c.Sub)
}

// cmdFB handles FB:/FASTBOOT:/FBK: commands.
func (e *Engine) cmdFB(dev usb.Device, item *config.Item, c Command) error {
	fb, err := fastboot.New(dev, e.timeoutOr(c, 0))
	if err != nil {
		return err
	}
	switch c.Sub {
	case "GETVAR":
		_, err := fb.GetVar(firstToken(c.Rest))
		return err

	case "FLASH":
		return e.cmdFBFlash(fb, c)
	case "DOWNLOAD":
		return e.cmdFBDownload(fb, c)
	case "UCP":
		return e.cmdFBCopy(fb, c)

	case "UCMD":
		return fb.Command("UCmd", ':', c.Rest)
	case "ACMD":
		return fb.Command("ACmd", ':', c.Rest)
	case "SYNC":
		return fb.Command("Sync", ':', c.Rest)
	case "OEM":
		return fb.Command("oem", ' ', c.Rest)
	case "ERASE":
		return fb.Command("erase", ':', c.Rest)
	case "REBOOT":
		return fb.Command("reboot", ':', c.Rest)
	case "CONTINUE":
		return fb.Command("continue", ':', c.Rest)
	case "BOOT":
		return fb.Command("boot", ':', c.Rest)
	case "SET_ACTIVE":
		return fb.Command("set_active", ':', c.Rest)
	case "FLASHING":
		return fb.Command("flashing", ':', c.Rest)
	}
	return fmt.Errorf("%s unsupported subcommand %q", c.Proto, c.Sub)
}

// cmdFBDownload handles "FB: download -f <file>" — load <file> into the device's
// download buffer (e.g. an mfg kernel+ramdisk for a subsequent bootm).
func (e *Engine) cmdFBDownload(fb *fastboot.FastBoot, c Command) error {
	fa := parseFlags(c.Rest, map[string]bool{"-f": true, "-format": true})
	file := fa.str("-f")
	if file == "" {
		return fmt.Errorf("%s download requires -f <file>", c.Proto)
	}
	data, err := e.Files.Get(file)
	if err != nil {
		return err
	}
	return fb.Download(data)
}

// cmdFBCopy handles "FBK: ucp <source> <dest>" where exactly one side is a remote
// path prefixed t: (uuu's FBCopy). Only the download direction (local source ->
// remote t:dest), which the mfg flash flow uses, is implemented.
func (e *Engine) cmdFBCopy(fb *fastboot.FastBoot, c Command) error {
	args := strings.Fields(c.Rest)
	if len(args) < 2 {
		return fmt.Errorf("%s ucp needs <source> <dest>", c.Proto)
	}
	src, dst := args[0], args[1]
	switch {
	case strings.HasPrefix(strings.ToLower(dst), "t:"): // local -> remote
		data, err := e.Files.Get(src)
		if err != nil {
			return err
		}
		return fb.Copy(data, src, dst[2:])
	case strings.HasPrefix(strings.ToLower(src), "t:"): // remote -> local
		return fmt.Errorf("%s ucp upload (t: source) not supported", c.Proto)
	default:
		return fmt.Errorf("%s ucp needs one remote path (t:<file>)", c.Proto)
	}
}

// cmdFBFlash handles "FB: flash [flags] <partition> <file>".
func (e *Engine) cmdFBFlash(fb *fastboot.FastBoot, c Command) error {
	fa := parseFlags(c.Rest, map[string]bool{"-S": true, "-scanlimited": true, "-bmap": true})
	if fa.has("-raw2sparse") {
		return fmt.Errorf("FB: flash -raw2sparse not supported in this build")
	}
	if len(fa.pos) < 2 {
		return fmt.Errorf("FB: flash needs <partition> <file>")
	}
	partition := fa.pos[0]
	file := fa.pos[1]
	img, err := e.Files.Get(file)
	if err != nil {
		return err
	}
	maxStr, err := fb.GetVar("max-download-size")
	if err != nil {
		return err
	}
	max := fastboot.ParseDownloadSize(maxStr)
	return fb.Flash(partition, img, max)
}
