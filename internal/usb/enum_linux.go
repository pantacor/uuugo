//go:build linux

package usb

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const sysUSBDevices = "/sys/bus/usb/devices"

// Enumerate lists all currently-connected USB devices by reading sysfs. This
// replaces libusb_get_device_list. Interface sub-nodes (names containing ':')
// and root hubs are skipped. The physical port path (the sysfs node name, e.g.
// "1-3.2") matches uuu's usbpath filter syntax.
func Enumerate() ([]DeviceInfo, error) {
	entries, err := os.ReadDir(sysUSBDevices)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var out []DeviceInfo
	for _, e := range entries {
		name := e.Name()
		// Skip interface nodes ("1-3.2:1.0") and bare controllers ("usb1").
		if strings.Contains(name, ":") {
			continue
		}
		dir := filepath.Join(sysUSBDevices, name)

		vid, ok1 := readHex16(dir, "idVendor")
		pid, ok2 := readHex16(dir, "idProduct")
		if !ok1 || !ok2 {
			continue
		}
		bcd, _ := readHex16(dir, "bcdDevice")
		bus := readInt(dir, "busnum")
		addr := readInt(dir, "devnum")
		if bus == 0 || addr == 0 {
			continue
		}

		info := DeviceInfo{
			VID:       vid,
			PID:       pid,
			BCDDevice: bcd,
			Bus:       bus,
			Addr:      addr,
			Path:      name,
			Serial:    readStr(dir, "serial"),
			DevNode:   devNode(bus, addr),
		}
		out = append(out, info)
	}
	return out, nil
}

func devNode(bus, addr int) string {
	return "/dev/bus/usb/" + pad3(bus) + "/" + pad3(addr)
}

func pad3(n int) string {
	s := strconv.Itoa(n)
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}

func readStr(dir, file string) string {
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readInt(dir, file string) int {
	s := readStr(dir, file)
	n, _ := strconv.Atoi(s)
	return n
}

// readHex16 reads a sysfs attribute that holds a 4-digit hex value (no 0x).
func readHex16(dir, file string) (uint16, bool) {
	s := readStr(dir, file)
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return 0, false
	}
	return uint16(n), true
}
