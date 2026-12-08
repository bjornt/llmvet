package prompt

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// isInvisible reports whether r is replaced by a visible `<U+XXXX>`: C0
// controls other than tab, DEL, C1 controls, bidi controls and zero-width
// characters. The UI shows the same set as badges, so it calls Invisible.
func isInvisible(r rune) bool {
	switch {
	case r == '\t':
		return false
	case r < 0x20 || r == 0x7f: // C0 controls and DEL
		return true
	case r >= 0x80 && r <= 0x9f: // C1 controls
		return true
	case r == 0x061c: // Arabic letter mark
		return true
	case r >= 0x200b && r <= 0x200f: // zero-width spaces, bidi marks
		return true
	case r >= 0x202a && r <= 0x202e: // bidi embeddings, overrides
		return true
	case r == 0x2060 || (r >= 0x2066 && r <= 0x2069): // word joiner, bidi isolates
		return true
	case r == 0xfeff: // zero-width no-break space
		return true
	}
	return false
}

// Invisible reports whether r is shown as `<U+XXXX>` in text for the agent
// and as a badge in the UI.
func Invisible(r rune) bool { return isInvisible(r) }

// Text sanitises a string shown outside a path: invalid UTF-8 becomes
// U+FFFD and every invisible character becomes `<U+XXXX>`. A newline is a
// line break in the output; callers that can't hold one split before calling.
func Text(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, isInvisible) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			b.WriteRune(0xfffd)
		case isInvisible(r):
			fmt.Fprintf(&b, "<U+%04X>", r)
		default:
			b.WriteRune(r)
		}
		i += n
	}
	return b.String()
}

// PathQuoted reports whether Path prints s in Git's C-quoted form: Git
// quotes a name that holds a control character (C1 controls included), a
// quote or a backslash, and one that isn't valid UTF-8 can't be shown as
// text.
func PathQuoted(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsAny(s, "\"\\") || strings.ContainsFunc(s, isControl)
}

// isControl reports whether r is a C0 control, DEL or a C1 control.
func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f
}

// Path prints a repository path: as it is, or in Git's C-quoted form when
// PathQuoted says so, so the agent can pass it to Git as it reads it.
func Path(s string) string {
	if !PathQuoted(s) {
		return s
	}
	return quotePath(s)
}

// quotePath prints s in Git's C-quoted form: each invalid byte and each
// byte of a C1 control as octal, as Git prints them; other characters
// as quoteRune escapes them.
func quotePath(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			// An invalid byte: octal, as Git would print it.
			fmt.Fprintf(&b, "\\%03o", s[i])
		case r >= 0x80 && r <= 0x9f:
			// A C1 control: octal per byte, as Git prints it.
			for _, c := range []byte(s[i : i+n]) {
				fmt.Fprintf(&b, "\\%03o", c)
			}
		default:
			b.WriteString(quoteRune(r))
		}
		i += n
	}
	b.WriteByte('"')
	return b.String()
}

// quoteRune escapes one character as Git's quote_c_style does. Valid UTF-8
// is kept as it is, so the name stays readable.
func quoteRune(r rune) string {
	switch r {
	case '"':
		return `\"`
	case '\\':
		return `\\`
	case '\a':
		return `\a`
	case '\b':
		return `\b`
	case '\f':
		return `\f`
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	case '\v':
		return `\v`
	}
	if isControl(r) {
		return fmt.Sprintf("\\%03o", r)
	}
	return string(r)
}

// maxSubject is where a commit subject is cut.
const maxSubject = 80

// Subject sanitises a commit subject for the prompt and cuts it to
// maxSubject characters, marking the cut with an ellipsis.
func Subject(s string) string {
	s = Text(s)
	if utf8.RuneCountInString(s) <= maxSubject {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == maxSubject {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString("…")
	return b.String()
}
