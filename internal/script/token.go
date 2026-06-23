// Package script implements the uuu command/script engine: the line grammar,
// command dispatch by protocol, the per-protocol run loop, and the built-in
// -b scripts. It is a native port of libuuu's cmd.cpp plus uuu's buildincmd.cpp.
package script

import (
	"strconv"
	"strings"
)

// NextParam extracts the next separator-delimited token from s starting at
// *pos, honoring double-quoted spans (quotes are retained). It mirrors
// get_next_param: leading separators are skipped, a quote toggles "inside",
// and the token ends at the next unquoted separator. *pos is advanced past the
// separator. Returns "" when exhausted.
func NextParam(s string, pos *int, sep byte) string {
	if *pos < 0 || *pos >= len(s) {
		*pos = len(s)
		return ""
	}
	// trim leading separators
	for *pos < len(s) && s[*pos] == sep {
		*pos++
	}
	quote := false
	end := -1
	for i := *pos; i < len(s); i++ {
		if s[i] == '"' {
			quote = !quote
		}
		if !quote && s[i] == sep {
			end = i
			break
		}
	}
	if end == -1 {
		end = len(s)
	}
	tok := s[*pos:end]
	*pos = end + 1
	return tok
}

// NextSpaceParam is NextParam with the default space separator.
func NextSpaceParam(s string, pos *int) string { return NextParam(s, pos, ' ') }

// RemoveSquareBrackets returns cmd up to the first '[' (drops "[-t 10000]").
func RemoveSquareBrackets(cmd string) string {
	if i := strings.IndexByte(cmd, '['); i >= 0 {
		return cmd[:i]
	}
	return cmd
}

// SquareBracketContent returns the text between the first '[' and ']', or "".
func SquareBracketContent(cmd string) string {
	start := strings.IndexByte(cmd, '[')
	if start < 0 {
		return ""
	}
	end := strings.IndexByte(cmd[start:], ']')
	if end < 0 {
		return ""
	}
	return cmd[start+1 : start+end]
}

// RemoveQuota strips surrounding/embedded double quotes (remove_quota).
func RemoveQuota(s string) string {
	return strings.ReplaceAll(s, "\"", "")
}

// StrToUint parses an unsigned integer, auto-detecting a "0x" hex prefix and
// otherwise using base 10. Mirrors str_to_uint (saturating semantics are left
// to callers). Returns ok=false on failure.
func StrToUint(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	base := 10
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		base = 16
		s = s[2:]
	}
	v, err := strconv.ParseUint(s, base, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// StrToUint32 is StrToUint clamped to uint32.
func StrToUint32(s string) (uint32, bool) {
	v, ok := StrToUint(s)
	if !ok || v > 0xFFFFFFFF {
		return 0, false
	}
	return uint32(v), true
}

// ToUpper uppercases ASCII (str_to_upper).
func ToUpper(s string) string { return strings.ToUpper(s) }
