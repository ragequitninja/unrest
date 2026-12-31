package runner

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// listWords joins names as a sentence does: "A, B and C".
func listWords(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// size writes n bytes as the page does, in powers of 1000: "1.2 GB".
func size(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10) + " bytes"
	}
	v, unit := float64(n), ""
	for _, u := range []string{"KB", "MB", "GB", "TB", "PB"} {
		v, unit = v/1000, u
		if v < 1000 {
			break
		}
	}
	if v < 10 {
		return strconv.FormatFloat(v, 'f', 1, 64) + " " + unit
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + " " + unit
}

// dated writes a backup's time as a sentence has it: "22 November 2026 at
// 03:00".
func dated(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("2 January 2006 at 15:04")
}

// unreadable is why restic couldn't read a file, and what to do, as the
// owner reads it.
func unreadable(msg string) string {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "permission denied"):
		return "Only its owner may read it. Leave it out, or make it readable."
	case strings.Contains(m, "input/output error"):
		return "The disk couldn't read it (input/output error). Look at the disk on the Main page."
	case strings.Contains(m, "no such file"), m == "does not exist":
		return "It went while it was being read. Nothing needs doing."
	case strings.Contains(m, "changed"):
		return "Changed while it was being read. It is picked up next time."
	}
	return "It couldn't be read. It is tried again next time."
}

// firstClause is the start of an error's text, up to the cause it wraps,
// as a sentence.
func firstClause(err error) string {
	s, _, _ := strings.Cut(err.Error(), ": ")
	return strings.TrimSuffix(s, ".") + "."
}

func lowerFirst(s string) string {
	c, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(c)) + s[n:]
}
