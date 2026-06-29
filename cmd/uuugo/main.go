// Command uuugo is a native (cgo-free, libusb-free) Go reimplementation of the
// NXP mfgtools "uuu" universal update utility. It speaks the i.MX ROM serial
// download (SDP/SDPS), SPL (SDPU/SDPV) and Android fastboot USB protocols
// directly via Linux usbfs.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pantacor/uuugo/internal/config"
	"github.com/pantacor/uuugo/internal/imgfmt"
	"github.com/pantacor/uuugo/internal/notify"
	"github.com/pantacor/uuugo/internal/script"
	"github.com/pantacor/uuugo/internal/usb"
)

const version = "uuugo 0.1.0 (native Go uuu, libuuu-compatible)"

func main() {
	os.Exit(run(os.Args[1:]))
}

type options struct {
	builtin     string
	builtinArgs []string
	daemon      bool
	verbose     bool
	dry         bool
	lsusb       bool
	lsusbAll    bool
	listBuiltin bool
	pathFilter  string
	serial      string
	waitTimeout time.Duration
	rest        []string // non-flag args (script file / image / one-shot)
}

func run(argv []string) int {
	opt, err := parseArgs(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "uuugo:", err)
		return 1
	}

	if opt.listBuiltin {
		printBuiltins()
		return 0
	}
	if opt.lsusb {
		return lsusb(opt.lsusbAll)
	}
	if len(argv) == 0 {
		usage()
		return 0
	}

	registerProgress(opt.verbose)

	// Resolver rooted at the current directory by default.
	files := imgfmt.NewFS("")
	eng := script.NewEngine(files)

	if err := loadScript(eng, files, opt); err != nil {
		fmt.Fprintln(os.Stderr, "uuugo:", err)
		return 1
	}

	if opt.dry {
		dumpDry(eng)
		return 0
	}

	runOpts := script.RunOptions{
		WaitTimeout:  opt.waitTimeout,
		PathFilter:   opt.pathFilter,
		SerialFilter: opt.serial,
	}
	if err := eng.Run(runOpts); err != nil {
		fmt.Fprintln(os.Stderr, "uuugo: error:", err)
		return 1
	}
	fmt.Println("Done")
	return 0
}

// loadScript installs commands into the engine based on the chosen mode.
func loadScript(eng *script.Engine, files *imgfmt.FS, opt options) error {
	switch {
	case opt.builtin != "":
		b, err := script.LookupBuiltin(opt.builtin)
		if err != nil {
			return err
		}
		text, err := b.Build(opt.builtinArgs)
		if err != nil {
			return err
		}
		return eng.Parse(text)

	case len(opt.rest) == 0:
		return fmt.Errorf("no script, image, or command given")

	case strings.HasSuffix(opt.rest[0], ":"):
		// One-shot command, e.g. "SDPS: boot -f flash.bin".
		return eng.ParseSingle(script.BuildOneShot(opt.rest))

	default:
		// A script file, an image, or a directory with uuu.auto.
		name := opt.rest[0]
		// If it's a uuu script file, root the resolver at its directory.
		if data, err := os.ReadFile(name); err == nil && script.IsScript(data) {
			files.BaseDir = filepath.Dir(name)
			return eng.Parse(string(data))
		}
		return eng.AutoDetectAndParse(name)
	}
}

func parseArgs(argv []string) (options, error) {
	var opt options
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch a {
		case "-b", "--brun":
			if i+1 >= len(argv) {
				return opt, fmt.Errorf("-b requires a script name")
			}
			opt.builtin = argv[i+1]
			opt.builtinArgs = append([]string{}, argv[i+2:]...)
			return opt, nil // everything after -b NAME are its args
		case "-d", "--daemon":
			opt.daemon = true
		case "-v", "--verbose":
			opt.verbose = true
		case "-dry", "--dry":
			opt.dry = true
		case "-lsusb":
			opt.lsusb = true
		case "-a", "--all":
			opt.lsusbAll = true
		case "-ls", "--list":
			opt.listBuiltin = true
		case "-V", "--version":
			fmt.Println(version)
			os.Exit(0)
		case "-h", "--help":
			usage()
			os.Exit(0)
		case "-m":
			if i+1 >= len(argv) {
				return opt, fmt.Errorf("-m requires a usb path")
			}
			opt.pathFilter = argv[i+1]
			i++
		case "-s", "--serial":
			if i+1 >= len(argv) {
				return opt, fmt.Errorf("-s requires a serial number")
			}
			opt.serial = argv[i+1]
			i++
		case "-t":
			if i+1 >= len(argv) {
				return opt, fmt.Errorf("-t requires seconds")
			}
			n, err := strconv.Atoi(argv[i+1])
			if err != nil {
				return opt, fmt.Errorf("-t: %v", err)
			}
			opt.waitTimeout = time.Duration(n) * time.Second
			i++
		default:
			// First non-flag token begins the positional args / one-shot cmd.
			opt.rest = append([]string{}, argv[i:]...)
			return opt, nil
		}
	}
	return opt, nil
}

func registerProgress(verbose bool) {
	notify.Register(func(e notify.Event) {
		switch e.Type {
		case notify.DevAttach:
			fmt.Printf("device: %s\n", e.Str)
		case notify.CmdStart:
			fmt.Printf(">> %s\n", e.Str)
		case notify.CmdInfo:
			if verbose && strings.TrimSpace(e.Str) != "" {
				fmt.Printf("   %s\n", strings.TrimRight(e.Str, "\x00\r\n"))
			}
		case notify.CmdEnd:
			if e.Status != 0 {
				fmt.Printf("   FAILED (%d)\n", e.Status)
			}
		}
	})
}

func lsusb(all bool) int {
	devs, err := usb.Enumerate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "uuugo:", err)
		return 1
	}
	cfg := config.New()
	fmt.Println("Connected known devices:")
	found := false
	for _, d := range devs {
		if it := cfg.Find(d.VID, d.PID, d.BCDDevice); it != nil {
			found = true
			fmt.Printf("  %s  %s %s (path %s)\n", d.String(), it.Protocol, it.Chip, d.Path)
		}
	}
	if !found {
		fmt.Println("  (none)")
	}
	if all {
		fmt.Printf("\nAll connected USB devices (%d):\n", len(devs))
		for _, d := range devs {
			fmt.Printf("  %s (path %s)\n", d.String(), d.Path)
		}
	}
	return 0
}

func printBuiltins() {
	fmt.Println("Built-in scripts (use: uuugo -b <name> [args...]):")
	for _, b := range script.ListBuiltins() {
		fmt.Printf("  %-10s %s\n", b.Name, b.Desc)
		if args := b.Args(); len(args) > 0 {
			fmt.Printf("             args: %s\n", strings.Join(args, " "))
		}
	}
}

func dumpDry(eng *script.Engine) {
	fmt.Println("# Dry run: parsed command groups")
	for _, proto := range eng.Protocols() {
		for _, c := range eng.Commands(proto) {
			fmt.Printf("%s\n", c.Line)
		}
	}
}

func usage() {
	fmt.Println(version)
	fmt.Println(`
Usage:
  uuugo <bootloader.bin>           boot/flash a bootloader image (auto-detect)
  uuugo <script>                   run a uuu script (uuu_version ...)
  uuugo -b <name> [args...]        run a built-in script (see -ls)
  uuugo PROTO: <subcmd> [args]     run a single one-shot command

Options:
  -b, --brun NAME      run built-in script NAME with following args
  -d, --daemon         keep running (daemon mode)
  -v, --verbose        verbose output (show device INFO lines)
  -m PATH              only use the USB device at sysfs path PATH
  -s SERIAL            only use the USB device with this serial number
  -t SECONDS           wait timeout for a matching device (0 = forever)
  -lsusb               list connected devices known to uuugo
  -a, --all            with -lsusb, also list every enumerated USB device
  -ls, --list          list built-in scripts
  -dry                 parse only; print the command list and exit
  -V, --version        print version
  -h, --help           this help`)
}
