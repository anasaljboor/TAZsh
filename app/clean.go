package app

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Byte caps for text from a remote server, "…" included.
const (
	maxSignal    = 32
	maxLine      = 256
	maxMultiLine = 4096
)

// cleanRemote makes text a remote server wrote safe to show: valid UTF-8, no control or format characters,
// no ANSI/OSC escape sequences, tabs as spaces, newlines (and U+2028/U+2029) only when multiline, at most limit bytes.
// Every string from a server goes through it before it reaches an event, error or response.
func cleanRemote(s string, multiline bool, limit int) string {
	rs := []rune(strings.ToValidUTF8(s, "�"))
	var b strings.Builder
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; {
		case r == 0x1b || r == 0x90 || r == 0x98 || r == 0x9b || r == 0x9d || r == 0x9e || r == 0x9f:
			i = escapeEnd(rs, i)
		case (r == '\n' || r == '\u2028' || r == '\u2029') && multiline: // U+2028/9 break lines in a GUI too
			b.WriteByte('\n')
		case r == '\n' || r == '\u2028' || r == '\u2029' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r): // Cf: e.g. U+202E, which reverses the text after it
		default:
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) <= limit {
		return out
	}
	cut := limit - len("…")
	for cut > 0 && !utf8.RuneStart(out[cut]) {
		cut--
	}
	return out[:cut] + "…"
}

// escapeEnd is the index of the last rune of the escape sequence starting at rs[i]:
// CSI (ESC [ or 0x9b), a string (OSC, DCS, SOS, PM, APC) up to BEL or ST, or ESC and one rune.
// An unterminated string runs to the end of the text.
func escapeEnd(rs []rune, i int) int {
	j := i + 1
	kind := rs[i]
	if kind == 0x1b {
		if j == len(rs) {
			return i
		}
		switch rs[j] { // the 7-bit form of each C1 introducer
		case '[':
			kind = 0x9b
		case ']':
			kind = 0x9d
		case 'P':
			kind = 0x90
		case 'X':
			kind = 0x98
		case '^':
			kind = 0x9e
		case '_':
			kind = 0x9f
		default:
			return j
		}
		j++
	}
	if kind == 0x9b {
		for j < len(rs) && rs[j] >= 0x20 && rs[j] <= 0x3f { // parameters and intermediates
			j++
		}
		if j < len(rs) && rs[j] >= 0x40 && rs[j] <= 0x7e {
			return j
		}
		return j - 1 // malformed: what follows is shown (and cleaned) as text
	}
	for ; j < len(rs); j++ {
		if rs[j] == 0x07 || rs[j] == 0x9c {
			return j
		}
		if rs[j] == 0x1b && j+1 < len(rs) && rs[j+1] == '\\' {
			return j + 1
		}
	}
	return len(rs) - 1
}
