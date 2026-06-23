//go:build darwin

package usb

import "fmt"

// scanned pairs a DeviceInfo with its live io_service_t handle.
type scanned struct {
	info    DeviceInfo
	service uint32
}

// scanDevices walks the IORegistry for USB devices via IOServiceMatching. The
// caller owns the returned io_service_t handles and must IOObjectRelease the
// ones it does not keep.
func scanDevices() ([]scanned, error) {
	if err := loadIOKit(); err != nil {
		return nil, err
	}
	// "IOUSBHostDevice" is the modern class (10.11+); "IOUSBDevice" is legacy.
	for _, class := range []string{"IOUSBHostDevice", "IOUSBDevice"} {
		match := ioServiceMatching(class)
		if match == nil {
			continue
		}
		var iter uint32
		// IOServiceGetMatchingServices consumes the match dictionary reference.
		if kr := ioServiceGetMatchingServices(kIOMainPortDefault, match, &iter); kr != kIOReturnSuccess {
			continue
		}
		var out []scanned
		for {
			svc := ioIteratorNext(iter)
			if svc == 0 {
				break
			}
			info, ok := readDeviceInfo(svc)
			if !ok {
				ioObjectRelease(svc)
				continue
			}
			out = append(out, scanned{info: info, service: svc})
		}
		ioObjectRelease(iter)
		if len(out) > 0 {
			return out, nil
		}
	}
	return nil, nil
}

// readDeviceInfo extracts the identifying properties from an IORegistry entry.
func readDeviceInfo(svc uint32) (DeviceInfo, bool) {
	vid, ok1 := cfNumberU32(svc, "idVendor")
	pid, ok2 := cfNumberU32(svc, "idProduct")
	if !ok1 || !ok2 {
		return DeviceInfo{}, false
	}
	bcd, _ := cfNumberU32(svc, "bcdDevice")
	loc, _ := cfNumberU32(svc, "locationID")
	addr, _ := cfNumberU32(svc, "USB Address")

	info := DeviceInfo{
		VID:       uint16(vid),
		PID:       uint16(pid),
		BCDDevice: uint16(bcd),
		Addr:      int(addr),
		// macOS has no sysfs port string; locationID uniquely identifies the
		// physical port and is used both as the display path and the match key.
		Path:    fmt.Sprintf("%08x", loc),
		Serial:  cfStringProp(svc, "USB Serial Number"),
		DevNode: "", // not applicable on macOS
	}
	return info, true
}

// Enumerate lists connected USB devices (replaces libusb_get_device_list).
func Enumerate() ([]DeviceInfo, error) {
	devs, err := scanDevices()
	if err != nil {
		return nil, err
	}
	out := make([]DeviceInfo, 0, len(devs))
	for _, d := range devs {
		out = append(out, d.info)
		ioObjectRelease(d.service)
	}
	return out, nil
}

// findService re-scans and returns the live io_service_t for the device that
// matches info (by vendor/product and locationID path). All other handles are
// released. The caller owns the returned service.
func findService(info DeviceInfo) (uint32, error) {
	devs, err := scanDevices()
	if err != nil {
		return 0, err
	}
	var found uint32
	for _, d := range devs {
		if found == 0 && d.info.VID == info.VID && d.info.PID == info.PID &&
			(info.Path == "" || d.info.Path == info.Path) {
			found = d.service
			continue
		}
		ioObjectRelease(d.service)
	}
	if found == 0 {
		return 0, fmt.Errorf("usb: device %s not found", info)
	}
	return found, nil
}
