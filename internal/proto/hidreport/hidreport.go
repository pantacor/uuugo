// Package hidreport implements the HID-report framing used by the i.MX ROM
// serial-download protocols (SDP and SDPS) on top of a usb.Device. It is the
// native port of libuuu's HIDReport (hidreport.cpp) plus the HID-specific bits
// of HIDTrans (trans.cpp): report-ID prefix byte, OUT chunking, the
// interrupt-OUT vs HID SET_REPORT control duality, and 64-byte IN reads.
package hidreport

import (
	"errors"
	"time"

	"github.com/pantacor/uuugo/internal/usb"
)

// Report IDs used by the i.MX ROM HID protocol.
const (
	ReportCommand = 1 // host->device command (SDP cmd / SDPS CBW)
	ReportDataOut = 2 // host->device data
	ReportHABInfo = 3 // device->host HAB security status
	ReportStatus  = 4 // device->host status / data-in
)

// HID class request and report-type constants.
const (
	hidSetReport      = 0x09
	hidReportTypeOut  = 0x02                                                            // high byte of wValue for an Output report
	ctrlOutClassIface = usb.EndpointOut | usb.RequestTypeClass | usb.RecipientInterface // 0x21
	defaultInEndpoint = 0x81
)

// Report carries out the HID report framing for one device.
type Report struct {
	dev       usb.Device
	outEP     uint8 // first OUT endpoint; 0 => use control SET_REPORT
	inEP      uint8 // interrupt-IN endpoint (0x81 by default)
	forceCtrl bool
	sizeOut   int // OUT payload chunk (1024 default, 1020 for some ROMs)
	sizeIn    int // IN payload size (64)
	timeout   time.Duration
	retries   int
}

// Option configures a Report.
type Option func(*Report)

// WithOutEndpoint forces the OUT endpoint address (e.g. ROM_INFO_HID_EP1 -> 1).
func WithOutEndpoint(ep uint8) Option { return func(r *Report) { r.outEP = ep } }

// WithPackSize sets the OUT payload chunk size (1020 for ROM_INFO_HID_PACK_SIZE_1020).
func WithPackSize(n int) Option { return func(r *Report) { r.sizeOut = n } }

// WithForceCtrl forces the SET_REPORT control path even if an OUT endpoint exists.
func WithForceCtrl(b bool) Option { return func(r *Report) { r.forceCtrl = b } }

// WithTimeout overrides the per-transfer timeout.
func WithTimeout(d time.Duration) Option { return func(r *Report) { r.timeout = d } }

// New builds a Report for dev, discovering endpoints from its descriptors.
func New(dev usb.Device, opts ...Option) *Report {
	r := &Report{
		dev:     dev,
		inEP:    defaultInEndpoint,
		sizeOut: 1024,
		sizeIn:  64,
		timeout: 1000 * time.Millisecond,
		retries: 2,
	}
	if out, ok := usb.FirstOut(dev.Endpoints()); ok {
		r.outEP = out
	}
	// If 0x81 isn't present, fall back to the discovered IN endpoint.
	if !hasEndpoint(dev.Endpoints(), r.inEP) {
		if in, ok := usb.FirstIn(dev.Endpoints()); ok {
			r.inEP = in
		}
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

func hasEndpoint(eps []usb.EndpointInfo, addr uint8) bool {
	for _, e := range eps {
		if e.Address == addr {
			return true
		}
	}
	return false
}

// OutPackageSize reports the current OUT chunk size.
func (r *Report) OutPackageSize() int { return r.sizeOut }

// SetOutPackageSize changes the OUT chunk size.
func (r *Report) SetOutPackageSize(n int) { r.sizeOut = n }

// writeRaw sends one already-framed report buffer (buf[0] is the report ID).
func (r *Report) writeRaw(buf []byte) error {
	return retry(r.retries, func() error {
		if r.outEP != 0 && !r.forceCtrl {
			_, err := r.dev.BulkTransfer(r.outEP, buf, r.timeout) // interrupt-OUT
			return err
		}
		reportID := uint16(buf[0])
		wValue := uint16(hidReportTypeOut)<<8 | reportID
		_, err := r.dev.ControlTransfer(ctrlOutClassIface, hidSetReport, wValue, 0, buf, r.timeout)
		return err
	})
}

// Write frames p into HID reports of the given report ID and sends them.
// Mirrors HIDReport::write: each report is [reportID][payload chunk]; for
// report ID 2 the payload is always padded to the full chunk size.
func (r *Report) Write(p []byte, reportID byte) error {
	sz := len(p)
	if sz == 0 {
		// Still emit a single (possibly padded) report.
		return r.sendChunk(p, 0, 0, reportID)
	}
	for off := 0; off < sz; off += r.sizeOut {
		s := sz - off
		if s > r.sizeOut {
			s = r.sizeOut
		}
		if err := r.sendChunk(p, off, s, reportID); err != nil {
			return err
		}
	}
	return nil
}

// sendChunk builds [reportID][p[off:off+s] padded if needed] and writes it.
func (r *Report) sendChunk(p []byte, off, s int, reportID byte) error {
	wire := s
	if reportID == ReportDataOut {
		wire = r.sizeOut // always full chunk for data reports
	}
	buf := make([]byte, wire+1)
	buf[0] = reportID
	if s > 0 {
		copy(buf[1:], p[off:off+s])
	}
	return r.writeRaw(buf)
}

// Read reads one IN report (up to sizeIn+1 bytes). The returned slice includes
// the leading report-ID byte, matching HIDReport::read.
func (r *Report) Read(buf []byte) (int, error) {
	need := r.sizeIn + 1
	if len(buf) < need {
		return 0, errors.New("hidreport: read buffer too small (need 65)")
	}
	var n int
	err := retry(r.retries, func() error {
		var e error
		n, e = r.dev.BulkTransfer(r.inEP, buf[:need], r.timeout) // interrupt-IN
		return e
	})
	return n, err
}

// retry repeats op up to n times, retrying only on timeouts (TransBase::write).
func retry(n int, op func() error) error {
	var err error
	for i := 0; i < n; i++ {
		if err = op(); err == nil {
			return nil
		}
		var t *usb.ErrTimeout
		if !errors.As(err, &t) {
			return err
		}
	}
	return err
}
