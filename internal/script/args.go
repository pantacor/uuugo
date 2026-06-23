package script

// tokenize splits a raw argument string into space-separated tokens, honoring
// double-quoted spans (quotes are removed from the returned tokens).
func tokenize(s string) []string {
	var out []string
	pos := 0
	for pos < len(s) {
		t := NextSpaceParam(s, &pos)
		if t != "" {
			out = append(out, RemoveQuota(t))
		}
		if pos > len(s) {
			break
		}
	}
	return out
}

// flagArgs parses a flag-style argument list. Flags listed in valueFlags take a
// following value; all others are treated as boolean switches. Tokens that are
// not flags (don't start with '-') are returned as positionals in order.
type flagArgs struct {
	values map[string]string
	bools  map[string]bool
	pos    []string
}

func parseFlags(rest string, valueFlags map[string]bool) flagArgs {
	fa := flagArgs{values: map[string]string{}, bools: map[string]bool{}}
	toks := tokenize(rest)
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if len(t) > 0 && t[0] == '-' {
			if valueFlags[t] && i+1 < len(toks) {
				fa.values[t] = toks[i+1]
				i++
			} else {
				fa.bools[t] = true
			}
			continue
		}
		fa.pos = append(fa.pos, t)
	}
	return fa
}

func (fa flagArgs) str(flag string) string { return fa.values[flag] }
func (fa flagArgs) has(flag string) bool   { return fa.bools[flag] }
func (fa flagArgs) uint(flag string) (uint64, bool) {
	v, ok := fa.values[flag]
	if !ok {
		return 0, false
	}
	return StrToUint(v)
}
