package domain

import "strings"

// IsControl reports whether r is a C0 or C1 control character or DEL, other than newline and
// tab. Text from the server is written by other users, and an ESC or BEL left in it drives the
// viewer's terminal: it can rewrite what is on screen, retitle the window, or replace the
// clipboard through OSC 52.
func IsControl(r rune) bool {
	return (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

// StripControls removes the characters IsControl reports from s.
func StripControls(s string) string {
	return strings.Map(func(r rune) rune {
		if IsControl(r) {
			return -1
		}
		return r
	}, s)
}
