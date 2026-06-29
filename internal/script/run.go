package script

import (
	"fmt"
	"time"

	"github.com/pantacor/uuugo/internal/notify"
	"github.com/pantacor/uuugo/internal/usb"
)

// Opener and Enumerator are injectable for tests; they default to the real
// usbfs implementations.
type Opener func(usb.DeviceInfo) (usb.Device, error)
type Enumerator func() ([]usb.DeviceInfo, error)

// RunOptions configures the hotplug-driven run loop.
type RunOptions struct {
	PollPeriod   time.Duration
	WaitTimeout  time.Duration // max wait for a matchable device (0 => wait forever)
	PathFilter   string        // -m usbpath (matches DeviceInfo.Path prefix)
	SerialFilter string
	Enumerate    Enumerator
	Open         Opener
}

func (o *RunOptions) defaults() {
	if o.PollPeriod <= 0 {
		o.PollPeriod = 200 * time.Millisecond
	}
	if o.Enumerate == nil {
		o.Enumerate = usb.Enumerate
	}
	if o.Open == nil {
		o.Open = usb.Open
	}
}

// Run drives the script against real (or injected) devices: it polls for USB
// devices, matches each newly-appeared device to a config item, and runs that
// protocol's command group. It returns when a "done" command executes, on the
// first command error, or when WaitTimeout elapses with no progress.
func (e *Engine) Run(opts RunOptions) error {
	opts.defaults()
	completed := map[string]bool{} // protocol -> ran
	seen := map[string]bool{}      // device instance key -> processed
	lastProgress := time.Now()

	for {
		devs, err := opts.Enumerate()
		if err != nil {
			return fmt.Errorf("enumerate: %w", err)
		}
		progressed := false
		for _, di := range devs {
			if opts.PathFilter != "" && di.Path != opts.PathFilter {
				continue
			}
			if opts.SerialFilter != "" && di.Serial != opts.SerialFilter {
				continue
			}
			// Key by device identity, not just bus/addr/path: after a stage
			// transition (SDP->SPL->U-Boot->mfg) the board re-enumerates at the same
			// port and often the same address but as a different device (new
			// VID/PID/protocol). Without the VID/PID/bcd in the key the new stage's
			// device collides with the previous one and gets skipped.
			key := fmt.Sprintf("%d.%d.%s.%04x:%04x.%04x", di.Bus, di.Addr, di.Path, di.VID, di.PID, di.BCDDevice)
			if seen[key] {
				continue
			}
			item := e.Cfg.Find(di.VID, di.PID, di.BCDDevice)
			if item == nil {
				continue
			}
			proto := item.Protocol
			if _, ok := e.groups[proto]; !ok {
				continue
			}
			if completed[proto] {
				continue
			}
			seen[key] = true
			progressed = true

			notify.Post(notify.Event{Type: notify.DevAttach, Str: di.String()})
			dev, err := opts.Open(di)
			if err != nil {
				return fmt.Errorf("open %s: %w", di, err)
			}
			done, rerr := e.RunProtocol(dev, item, proto)
			dev.Close()
			if rerr != nil {
				return rerr
			}
			completed[proto] = true
			if done {
				notify.Post(notify.Event{Type: notify.Done})
				return nil
			}
		}

		if progressed {
			lastProgress = time.Now()
		} else if opts.WaitTimeout > 0 && time.Since(lastProgress) > opts.WaitTimeout {
			return fmt.Errorf("timeout waiting for a matching USB device")
		}
		time.Sleep(opts.PollPeriod)
	}
}
