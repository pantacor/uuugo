package script

import (
	"fmt"
	"time"

	"github.com/pantacor/uuugo/internal/config"
	"github.com/pantacor/uuugo/internal/imgfmt"
	"github.com/pantacor/uuugo/internal/notify"
	"github.com/pantacor/uuugo/internal/usb"
)

// Engine parses a uuu script and runs its commands, grouped by protocol,
// against matched devices. It is the native port of cmd.cpp's command map and
// run loop.
type Engine struct {
	Cfg     *config.Config
	Files   imgfmt.Resolver
	groups  map[string][]Command
	order   []string // protocol order of first appearance
	Verbose bool
}

// NewEngine builds an engine with the built-in config table and a file resolver.
func NewEngine(files imgfmt.Resolver) *Engine {
	return &Engine{
		Cfg:    config.New(),
		Files:  files,
		groups: map[string][]Command{},
	}
}

// Parse parses a script: CFG: lines are applied to the config immediately
// (they configure device matching); other lines are grouped by protocol.
func (e *Engine) Parse(text string) error {
	lines, err := splitScript(text)
	if err != nil {
		return err
	}
	for _, line := range lines {
		c := parseLine(line)
		if c.Proto == "CFG:" {
			if err := e.applyCFG(c); err != nil {
				return err
			}
			continue
		}
		if _, ok := e.groups[c.Proto]; !ok {
			e.order = append(e.order, c.Proto)
		}
		e.groups[c.Proto] = append(e.groups[c.Proto], c)
	}
	return nil
}

// ParseSingle parses a single one-shot command (a token ending in ':').
func (e *Engine) ParseSingle(line string) error { return e.Parse(line) }

// Protocols returns the protocol groups in first-seen order.
func (e *Engine) Protocols() []string { return e.order }

// Commands returns the commands for a protocol group.
func (e *Engine) Commands(proto string) []Command { return e.groups[proto] }

// applyCFG handles a "CFG: PROTO -vid .. -pid .. [-bcd..] [-chip ..]" line.
func (e *Engine) applyCFG(c Command) error {
	// Re-tokenize from the proto token onward: "CFG: SDPS -vid 0x.. -pid 0x.."
	pos := 0
	first := ToUpper(NextSpaceParam(c.Line, &pos)) // "CFG:"
	if first != "CFG:" {
		// Defensive: the line started with CFG: already consumed by parseLine.
	}
	proto := NextSpaceParam(c.Line, &pos)
	if proto == "" {
		return fmt.Errorf("CFG: missing protocol")
	}
	it := config.Item{Protocol: ToUpper(proto), BcdMax: 0xFFFF}
	for pos < len(c.Line) {
		flag := NextSpaceParam(c.Line, &pos)
		if flag == "" {
			break
		}
		val := NextSpaceParam(c.Line, &pos)
		ok := true
		var n uint64
		switch flag {
		case "-pid":
			n, ok = StrToUint(val)
			it.PID = uint16(n)
		case "-vid":
			n, ok = StrToUint(val)
			it.VID = uint16(n)
		case "-bcdversion":
			n, ok = StrToUint(val)
			it.BcdMin, it.BcdMax = uint16(n), uint16(n)
		case "-bcdmin":
			n, ok = StrToUint(val)
			it.BcdMin = uint16(n)
		case "-bcdmax":
			n, ok = StrToUint(val)
			it.BcdMax = uint16(n)
		case "-chip":
			it.Chip = val
		case "-compatible":
			it.Compatible = val
		}
		if !ok {
			return fmt.Errorf("CFG: bad value %q for %s", val, flag)
		}
	}
	e.Cfg.Upsert(it)
	return nil
}

// errDone signals that a protocol group hit its "done" command.
type errDone struct{}

func (errDone) Error() string { return "done" }

// RunProtocol executes the command group for a protocol against a device that
// matched item. Commands run in order; execution stops on the first error and
// after a "done" command. Returns whether a "done" command was reached. This is
// the directly-testable execution unit.
func (e *Engine) RunProtocol(dev usb.Device, item *config.Item, proto string) (done bool, err error) {
	cmds := e.groups[proto]
	notify.Post(notify.Event{Type: notify.CmdTotal, Total: uint64(len(cmds))})
	for i, c := range cmds {
		notify.Post(notify.Event{Type: notify.CmdIndex, Index: uint64(i)})
		notify.Post(notify.Event{Type: notify.CmdStart, Str: c.Line})
		rerr := e.runOne(dev, item, c)
		status := 0
		if rerr != nil {
			if _, isDone := rerr.(errDone); isDone {
				notify.Post(notify.Event{Type: notify.CmdEnd, Status: 0})
				return true, nil
			}
			status = 1
		}
		notify.Post(notify.Event{Type: notify.CmdEnd, Status: status})
		if rerr != nil {
			return false, fmt.Errorf("%s: %w", c.Line, rerr)
		}
	}
	return false, nil
}

// runOne dispatches a single command.
func (e *Engine) runOne(dev usb.Device, item *config.Item, c Command) error {
	// Common (_ALL:) commands.
	switch c.Sub {
	case "DONE":
		return errDone{}
	case "DELAY":
		if ms, ok := StrToUint(firstToken(c.Rest)); ok {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
		return nil
	}

	switch c.Proto {
	case "SDPS:":
		return e.cmdSDPS(dev, item, c)
	case "SDP:", "SDPU:", "SDPV:":
		return e.cmdSDP(dev, item, c)
	case "FB:", "FASTBOOT:", "FBK:":
		return e.cmdFB(dev, item, c)
	}
	return fmt.Errorf("unsupported command: %s", c.Line)
}

func firstToken(s string) string {
	pos := 0
	return NextSpaceParam(s, &pos)
}

func (e *Engine) timeoutOr(c Command, def time.Duration) time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return def
}
