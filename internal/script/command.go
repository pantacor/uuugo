package script

import (
	"strings"
	"time"
)

// Command is one parsed script line: a protocol prefix, a subcommand, the raw
// remainder (args), and an optional per-command timeout from "[-t ms]".
type Command struct {
	Proto   string        // normalized, e.g. "SDPS:", "SDP:", "FB:", "CFG:"
	Sub     string        // uppercased subcommand, e.g. "BOOT" ("" for CFG:)
	Rest    string        // remainder after the subcommand (raw)
	Line    string        // full original line
	Timeout time.Duration // from "[-t ms]"; 0 if unset
}

// Key is the dispatch key (Proto+Sub), e.g. "SDPS:BOOT".
func (c Command) Key() string { return c.Proto + c.Sub }

// parseLine parses one script line into a Command. Mirrors the tokenizing in
// create_cmd_obj / insert_one_cmd: protocol up to ':', then the subcommand.
func parseLine(line string) Command {
	pos := 0
	protoRaw := NextParam(line, &pos, ':') // e.g. "SDPS[-t 10000]"
	proto := ToUpper(RemoveSquareBrackets(protoRaw)) + ":"

	var timeout time.Duration
	if bc := SquareBracketContent(protoRaw); bc != "" {
		bpos := 0
		if flag := NextSpaceParam(bc, &bpos); flag == "-t" {
			if ms, ok := StrToUint(NextSpaceParam(bc, &bpos)); ok {
				timeout = time.Duration(ms) * time.Millisecond
			}
		}
	}

	subStart := pos
	sub := ToUpper(NextSpaceParam(line, &pos))
	rest := ""
	if pos <= len(line) && pos > subStart {
		rest = line[pos:]
	}
	return Command{Proto: proto, Sub: sub, Rest: rest, Line: line, Timeout: timeout}
}

// splitScript splits raw script text into command lines, applying the same
// rules as parser_cmd_list_file: drop '\r', split on '\n'/NUL/EOF, honor the
// "uuu_version" directive, skip blank/short lines and '#' comments.
func splitScript(text string) ([]string, error) {
	var lines []string
	var sb strings.Builder
	flush := func() {
		s := sb.String()
		sb.Reset()
		if strings.HasPrefix(s, "uuu_version") {
			// Version gate: we always satisfy it (host version is current).
			return
		}
		if len(s) > 1 && s[0] != '#' {
			lines = append(lines, s)
		}
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '\r' {
			continue
		}
		if c != '\n' {
			sb.WriteByte(c)
		}
		if c == '\n' || c == 0 || i == len(text)-1 {
			flush()
		}
	}
	return lines, nil
}
