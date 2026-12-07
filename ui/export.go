// YAML export (`e`): the rows shown in the current view, or the open
// detail, written into the download folder. The emitter is a small local
// writer — no YAML dependency — that quotes only the scalars a YAML parser
// could otherwise misread (numbers, booleans, timestamps, indicators), so
// what lands on disk parses back to exactly the values on screen.
package ui

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"clouds/cloud"
)

// exportView writes the rows currently shown (filtered and sorted as on
// screen) to the download folder.
func (m *Model) exportView() tea.Cmd {
	vs := m.top()
	if vs == nil || len(m.rows) == 0 {
		m.setStat("nothing to export — e writes the rows shown in the current view", true)
		return nil
	}
	stamp := time.Now().Format("2006-01-02 15:04:05")
	header := fmt.Sprintf("clouds export — %s — %s — %d rows", vs.viewID, stamp, len(m.rows))
	fname := exportFilename(vs.viewID, "") + ".yaml"
	return m.writeExport(header, exportYAML(header, m.rows), fname, fmt.Sprintf("%d rows", len(m.rows)))
}

// exportDetail writes the open detail view's resource.
func (m *Model) exportDetail() tea.Cmd {
	stamp := time.Now().Format("2006-01-02 15:04:05")
	header := fmt.Sprintf("clouds export — %s — %s", m.detail.Kind, stamp)
	fname := exportFilename(strings.TrimPrefix(m.detail.Kind, "azure/"), m.detail.Name) + ".yaml"
	return m.writeExport(header, exportResourceYAML(header, m.detail), fname, m.detail.Name)
}

// writeExport saves one export and reports the destination.
func (m *Model) writeExport(header, body, fname, what string) tea.Cmd {
	path := cloud.SafePath(m.opts.DownloadDir, "", fname)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		m.setStat(fmt.Sprintf("export failed: %v", err), true)
		return nil
	}
	m.setStat(fmt.Sprintf("✓ exported %s → %s", what, path), false)
	return nil
}

// exportFilename derives `<provider>-<view>[-<name>]` from a viewID
// ("aws/s3/demo-assets") and an optional resource name, keeping it to a
// filesystem-safe length.
func exportFilename(viewID, name string) string {
	r := strings.NewReplacer("/", "-", ":", "-", " ", "-", "\\", "-")
	out := r.Replace(viewID)
	if name != "" {
		out += "-" + r.Replace(name)
	}
	return cloud.Trunc(out, 96)
}

// exportYAML renders rows as a YAML sequence of mappings, oldest detail
// dropped, exactly the shape of the table on screen.
func exportYAML(header string, rs []cloud.Resource) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", header)
	if len(rs) == 0 {
		b.WriteString("[]\n")
		return b.String()
	}
	for _, r := range rs {
		var inner strings.Builder
		writeResourceMap(&inner, r, "  ")
		// Merge the sequence dash onto the first key line.
		s := inner.String()
		b.WriteString("- " + s[2:])
	}
	return b.String()
}

// exportResourceYAML renders one resource as a top-level mapping (the
// detail view's export).
func exportResourceYAML(header string, r cloud.Resource) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", header)
	writeResourceMap(&b, r, "")
	return b.String()
}

// writeResourceMap writes one resource as a YAML mapping at the given base
// indent. Empty values are omitted.
func writeResourceMap(b *strings.Builder, r cloud.Resource, indent string) {
	writeScalar(b, indent, "name", r.Name)
	writeScalar(b, indent, "id", r.ID)
	writeScalar(b, indent, "kind", r.Kind)
	writeScalar(b, indent, "region", r.Region)
	if len(r.Fields) > 0 {
		fmt.Fprintf(b, "%sfields:\n", indent)
		for _, f := range r.Fields {
			writeScalar(b, indent+"  ", f.Key, f.Value)
		}
	}
	writeScalar(b, indent, "console", r.Console)
	if strings.TrimSpace(r.Detail) != "" {
		writeBlock(b, indent, "detail", r.Detail)
	}
}

// writeScalar writes one `key: value` line, quoting the value only when an
// unquoted plain scalar could be misread.
func writeScalar(b *strings.Builder, indent, key, val string) {
	if val == "" {
		return
	}
	if yamlPlain(val) {
		fmt.Fprintf(b, "%s%s: %s\n", indent, key, val)
		return
	}
	fmt.Fprintf(b, "%s%s: %s\n", indent, key, yamlDoubleQuote(val))
}

// writeBlock writes a multi-line value as an indented literal block scalar,
// stripping control characters and trailing whitespace per line so the
// block cannot corrupt its own indentation.
func writeBlock(b *strings.Builder, indent, key, s string) {
	fmt.Fprintf(b, "%s%s: |\n", indent, key)
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimRight(ln, " \t\r")
		ln = strings.Map(func(r rune) rune {
			if r == '\t' || (r >= 0x20 && r != 0x7f) {
				return r
			}
			return -1
		}, ln)
		if ln == "" {
			b.WriteByte('\n')
		} else {
			fmt.Fprintf(b, "%s  %s\n", indent, ln)
		}
	}
}

// yamlPlain reports whether s can be emitted as an unquoted YAML plain
// scalar without changing meaning: it must not be empty, look like a
// number, boolean, null or timestamp, start with an indicator character,
// or contain a `: ` / ` #` sequence.
func yamlPlain(s string) bool {
	if s == "" || len(s) > 512 || s != strings.TrimSpace(s) {
		return false
	}
	switch strings.ToLower(s) { // YAML 1.1 parsers also take y/n/on/off
	case "true", "false", "yes", "no", "on", "off", "y", "n", "null", "nil", "none", "~":
		return false
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return false
	}
	if _, err := time.Parse(time.RFC3339, s); err == nil {
		return false
	}
	if _, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
		return false
	}
	switch s[0] { // plain scalars cannot open with an indicator
	case '-', '?', ':', ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`':
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return false
		}
		if c == ':' && (i+1 == len(s) || s[i+1] == ' ') {
			return false
		}
		if c == '#' && i > 0 && s[i-1] == ' ' {
			return false
		}
	}
	return true
}

// yamlDoubleQuote renders s as a double-quoted YAML scalar with escapes for
// everything a parser would otherwise act on.
func yamlDoubleQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
