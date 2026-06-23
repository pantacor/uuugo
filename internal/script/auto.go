package script

import (
	"fmt"
	"strings"
)

// DefaultBootScript builds the implicit script for "uuugo <bootloader>" when the
// file is not itself a uuu script. Mirrors added_default_boot_cmd: it tries the
// stream (SDPS), classic SDP, and the SPL SDPU/SDPV paths; only the one whose
// device actually attaches will run.
func DefaultBootScript(filename string) string {
	q := "\"" + filename + "\""
	var b strings.Builder
	fmt.Fprintf(&b, "SDPS: boot -f %s\n", q)
	b.WriteString("SDPS: done\n")
	fmt.Fprintf(&b, "SDP: boot -f %s\n", q)
	b.WriteString("SDP: done\n")
	fmt.Fprintf(&b, "SDPU: write -f %s -offset 0x57c00\n", q)
	b.WriteString("SDPU: jump\n")
	b.WriteString("SDPU: done\n")
	fmt.Fprintf(&b, "SDPV: write -f %s -skipspl\n", q)
	b.WriteString("SDPV: jump\n")
	b.WriteString("SDPV: done\n")
	return b.String()
}

// IsScript reports whether data begins with the "uuu_version" magic.
func IsScript(data []byte) bool {
	return len(data) >= 11 && string(data[:11]) == "uuu_version"
}

// AutoDetectAndParse loads filename and parses it as a script if it carries the
// uuu_version magic (or a sibling uuu.auto exists), otherwise installs the
// default boot script. Mirrors uuu_auto_detect_file.
func (e *Engine) AutoDetectAndParse(filename string) error {
	if data, err := e.Files.Get(filename + "/uuu.auto"); err == nil {
		return e.Parse(string(data))
	}
	data, err := e.Files.Get(filename)
	if err != nil {
		return err
	}
	if IsScript(data) {
		return e.Parse(string(data))
	}
	return e.Parse(DefaultBootScript(filename))
}

// BuildOneShot assembles a single-command line from argv tokens, quoting tokens
// that contain spaces unless they end in ':'. Mirrors the one-shot assembly in
// uuu.cpp.
func BuildOneShot(args []string) string {
	var parts []string
	for _, a := range args {
		if strings.ContainsRune(a, ' ') && !strings.HasSuffix(a, ":") {
			parts = append(parts, "\""+a+"\"")
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}
