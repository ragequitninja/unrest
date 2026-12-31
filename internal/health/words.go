package health

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// clock words times on the server's clock as seen from now: "last night",
// "tonight at 03:30", "since Monday".
type clock struct {
	now time.Time
	loc *time.Location
}

// days is how many calendar days t is from today: -1 yesterday, 1 tomorrow.
func (c clock) days(t time.Time) int {
	y, m, d := t.In(c.loc).Date()
	ny, nm, nd := c.now.In(c.loc).Date()
	a := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	b := time.Date(ny, nm, nd, 0, 0, 0, 0, time.UTC)
	return int(a.Sub(b).Hours() / 24)
}

func (c clock) hour(t time.Time) int { return t.In(c.loc).Hour() }

func (c clock) hhmm(t time.Time) string { return t.In(c.loc).Format("15:04") }

// night reports whether t was in the night before this morning.
func (c clock) night(t time.Time) bool {
	n := c.days(t)
	return n == 0 && c.hour(t) < 6 || n == -1 && c.hour(t) >= 18
}

func (c clock) weekday(t time.Time) string { return t.In(c.loc).Weekday().String() }

// dayMonth: "16 November", with the year when it isn't this one.
func (c clock) dayMonth(t time.Time) string {
	l := t.In(c.loc)
	s := fmt.Sprintf("%d %s", l.Day(), l.Month())
	if l.Year() != c.now.In(c.loc).Year() {
		s += " " + strconv.Itoa(l.Year())
	}
	return s
}

// dateLong: "Monday 16 November".
func (c clock) dateLong(t time.Time) string { return c.weekday(t) + " " + c.dayMonth(t) }

// lastRan ends a sentence with when something ran: "last night", "today at
// 06:00", "yesterday", "on Sunday", "on 16 November".
func (c clock) lastRan(t time.Time) string {
	switch n := c.days(t); {
	case c.night(t):
		return "last night"
	case n == 0:
		return "today at " + c.hhmm(t)
	case n == -1:
		return "yesterday"
	case n > -7:
		return "on " + c.weekday(t)
	}
	return "on " + c.dayMonth(t)
}

// whose names a past run by its time: "last night's", "Sunday's".
func (c clock) whose(t time.Time) string {
	switch n := c.days(t); {
	case c.night(t):
		return "last night's"
	case n == 0:
		return "today's"
	case n > -7:
		return c.weekday(t) + "'s"
	}
	return c.dayMonth(t) + "'s"
}

// at is a past time to put after a verb: "at 03:30", "yesterday at 03:30".
func (c clock) at(t time.Time) string {
	switch n := c.days(t); {
	case n == 0:
		return "at " + c.hhmm(t)
	case n == -1:
		return "yesterday at " + c.hhmm(t)
	case n > -7:
		return "on " + c.weekday(t) + " at " + c.hhmm(t)
	}
	return "on " + c.dayMonth(t) + " at " + c.hhmm(t)
}

// dayAt is a past time with its day: "today at 03:14", "yesterday at
// 18:20".
func (c clock) dayAt(t time.Time) string {
	if c.days(t) == 0 {
		return "today at " + c.hhmm(t)
	}
	return c.at(t)
}

// next is when something runs next: "tonight at 03:30", "on Sunday at
// 05:00".
func (c clock) next(t time.Time) string {
	n, h := c.days(t), c.hour(t)
	switch {
	case n == 0 && h >= 18 || n == 1 && h < 6:
		return "tonight at " + c.hhmm(t)
	case n <= 0:
		return "at " + c.hhmm(t)
	case n == 1:
		return "tomorrow at " + c.hhmm(t)
	case n < 7:
		return "on " + c.weekday(t) + " at " + c.hhmm(t)
	}
	return "on " + c.dateLong(t) + " at " + c.hhmm(t)
}

// since: "since last night", "since Monday".
func (c clock) since(t time.Time) string {
	switch n := c.days(t); {
	case c.night(t):
		return "since last night"
	case n == 0:
		return "since " + c.hhmm(t)
	case n == -1:
		return "since yesterday"
	case n > -7:
		return "since " + c.weekday(t)
	}
	return "since " + c.dayMonth(t)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

var small = []string{"no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}

// count writes a small number out: "two".
func count(n int) string {
	if n >= 0 && n < len(small) {
		return small[n]
	}
	return strconv.Itoa(n)
}

func listWords(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// the puts "the" before a destination's name that is a common noun, as
// "USB disk" or "backup server" is, and not before a proper name such as
// "Backblaze B2" or "Mum's house".
func the(name string) string {
	words := strings.Fields(name)
	if len(words) == 0 {
		return name
	}
	last, _ := utf8.DecodeRuneInString(words[len(words)-1])
	first := strings.ToLower(words[0])
	switch {
	case !unicode.IsLower(last), strings.HasSuffix(first, "'s"):
		return name
	case first == "the" || first == "a" || first == "my" || first == "our" || first == "your":
		return name
	}
	return "the " + name
}

// warnWords is how long the owner waits to be told, as Settings words it.
func warnWords(days int) string {
	switch days {
	case 7:
		return "a week"
	case 14:
		return "two weeks"
	}
	return plural(days, "day", "days")
}

// firstSentence is a notification's body: the text's first sentence.
func firstSentence(text string) string {
	if i := strings.Index(text, ". "); i >= 0 {
		return text[:i+1]
	}
	return text
}
