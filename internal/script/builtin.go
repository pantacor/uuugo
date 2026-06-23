package script

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
)

//go:embed builtins/emmc_burn_loader.lst
var scriptEmmc string

//go:embed builtins/emmc_burn_all.lst
var scriptEmmcAll string

//go:embed builtins/fat_write.lst
var scriptFatWrite string

//go:embed builtins/nand_burn_loader.lst
var scriptNand string

//go:embed builtins/qspi_burn_loader.lst
var scriptQspi string

//go:embed builtins/fspinand_burn_loader.lst
var scriptSpiNand string

//go:embed builtins/sd_burn_loader.lst
var scriptSd string

//go:embed builtins/sd_burn_all.lst
var scriptSdAll string

//go:embed builtins/spl_boot.lst
var scriptSpl string

//go:embed builtins/nvme_burn_all.lst
var scriptNvmeAll string

// Builtin is a parsed built-in script with its argument list.
type Builtin struct {
	Name string
	Desc string
	Text string
	args []builtinArg
}

type builtinArg struct {
	name     string
	optional bool
	fallback string // for optional args: the arg name to inherit from
}

// builtinOrder preserves the registration order (for listing).
var builtinOrder = []string{"emmc", "emmc_all", "fat_write", "nand", "qspi", "spi_nand", "sd", "sd_all", "spl", "nvme_all"}

var builtinText = map[string]string{
	"emmc":      scriptEmmc,
	"emmc_all":  scriptEmmcAll,
	"fat_write": scriptFatWrite,
	"nand":      scriptNand,
	"qspi":      scriptQspi,
	"spi_nand":  scriptSpiNand,
	"sd":        scriptSd,
	"sd_all":    scriptSdAll,
	"spl":       scriptSpl,
	"nvme_all":  scriptNvmeAll,
}

var builtinDesc = map[string]string{
	"emmc":      "burn boot loader to eMMC boot partition",
	"emmc_all":  "burn whole image to eMMC",
	"fat_write": "update one file in fat partition (uboot fastboot running)",
	"nand":      "burn boot loader to NAND flash",
	"qspi":      "burn boot loader to qspi nor flash",
	"spi_nand":  "burn boot loader to spi nand flash",
	"sd":        "burn boot loader to sd card",
	"sd_all":    "burn whole image to sd card",
	"spl":       "boot spl and uboot",
	"nvme_all":  "burn whole image to nvme storage",
}

// argNameRe finds "@_x" / " _x" argument occurrences (buildincmd.cpp regex).
var argNameRe = regexp.MustCompile(`[@ ](_\S+)`)

// LookupBuiltin returns the parsed built-in script named name.
func LookupBuiltin(name string) (*Builtin, error) {
	text, ok := builtinText[name]
	if !ok {
		return nil, fmt.Errorf("unknown built-in script %q", name)
	}
	b := &Builtin{Name: name, Desc: builtinDesc[name], Text: text}
	b.parseArgs()
	return b, nil
}

// ListBuiltins returns the built-in scripts in registration order.
func ListBuiltins() []*Builtin {
	var out []*Builtin
	for _, n := range builtinOrder {
		b, _ := LookupBuiltin(n)
		out = append(out, b)
	}
	return out
}

func (b *Builtin) parseArgs() {
	seen := map[string]bool{}
	for _, m := range argNameRe.FindAllStringSubmatch(b.Text, -1) {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		arg := builtinArg{name: name}
		// Look for a declaration "@<name> ... [fallback] ... |".
		decl := "@" + name
		if pos := strings.Index(b.Text, decl); pos >= 0 {
			if bar := strings.IndexByte(b.Text[pos:], '|'); bar >= 0 {
				def := b.Text[pos : pos+bar]
				if lb := strings.IndexByte(def, '['); lb >= 0 {
					if rb := strings.IndexByte(def[lb:], ']'); rb >= 0 {
						arg.optional = true
						arg.fallback = def[lb+1 : lb+rb]
					}
				}
			}
		}
		b.args = append(b.args, arg)
	}
}

// Args returns the argument names (for help / validation).
func (b *Builtin) Args() []string {
	out := make([]string, len(b.args))
	for i, a := range b.args {
		out[i] = a.name
	}
	return out
}

// Build substitutes the provided positional args into the script text.
// Mirrors replace_script_args including optional-arg fallback resolution.
func (b *Builtin) Build(args []string) (string, error) {
	// Validate required args are present.
	for i, a := range b.args {
		if i >= len(args) && !a.optional {
			return "", fmt.Errorf("built-in %q requires argument %s", b.Name, a.name)
		}
	}
	script := b.Text
	for i := 0; i < len(args) && i < len(b.args); i++ {
		script = replaceStr(script, b.args[i].name, args[i])
	}
	// Optional args not supplied: inherit from their fallback arg's value.
	for i := len(args); i < len(b.args); i++ {
		if !b.args[i].optional {
			continue
		}
		for j := range b.args {
			if b.args[j].name == b.args[i].fallback && j < len(args) {
				script = replaceStr(script, b.args[i].name, args[j])
				break
			}
		}
	}
	return script, nil
}

// replaceStr replaces key with replace where key is at the string start or
// preceded by a space; if replace ends in .bz2/.zst it gets a "/*" glob suffix.
// Faithful port of replace_str (buildincmd.cpp).
func replaceStr(str, key, replace string) string {
	if len(replace) > 4 {
		if replace[len(replace)-1] == '"' {
			s5 := strings.ToUpper(replace[len(replace)-5:])
			if s5 == ".BZ2" || s5 == ".ZST" { // 4-char ext + closing quote
				replace = replace[:len(replace)-1] + "/*\""
			}
		} else {
			s4 := strings.ToUpper(replace[len(replace)-4:])
			if s4 == ".BZ2" || s4 == ".ZST" {
				replace += "/*"
			}
		}
	}
	var sb strings.Builder
	for j := 0; j < len(str); {
		if strings.HasPrefix(str[j:], key) && (j == 0 || str[j-1] == ' ') {
			sb.WriteString(replace)
			j += len(key)
		} else {
			sb.WriteByte(str[j])
			j++
		}
	}
	return sb.String()
}
