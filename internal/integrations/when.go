package integrations

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	clock   = `(\d{1,2}(?::\d{2})?\s?(?:am|pm)?|noon|midnight)`
	weekday = `(?:next )?(?:monday|tuesday|wednesday|thursday|friday|saturday|sunday|mon|tue|tues|wed|thu|thur|thurs|fri|sat|sun)`
)

// The time expressions /remind understands. Groups: amount, unit | day, time | time, day.
var whenRE = regexp.MustCompile(`(?i)\b(?:in (\d{1,4}|an?) ?(seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|weeks?|[smhdw])\b` +
	`|(?:on )?\b(today|tonight|tomorrow|` + weekday + `)\b(?:(?: at)? ` + clock + `(?:\b|$))?` +
	`|at ` + clock + `(?: (today|tomorrow|` + weekday + `))?(?:\b|$))`)

var weekdays = map[string]time.Weekday{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// parseWhen finds a time in s, read in now's time zone, and returns it with the rest of the text. When there are
// several candidates the one at the end wins, then the one at the start: "about friday in 2 hours" is in 2 hours.
func parseWhen(s string, now time.Time) (at time.Time, rest string, ok bool) {
	s = strings.Join(strings.Fields(s), " ")
	all := whenRE.FindAllStringSubmatchIndex(s, -1)
	if len(all) == 0 {
		return at, s, false
	}
	m := all[len(all)-1]
	if strings.Trim(s[m[1]:], " .!") != "" && all[0][0] <= len("me to ") {
		m = all[0]
	}
	g := func(i int) string {
		if m[2*i] < 0 {
			return ""
		}
		return strings.ToLower(s[m[2*i]:m[2*i+1]])
	}
	if g(1) != "" {
		n, err := strconv.Atoi(g(1))
		if err != nil {
			n = 1
		}
		unit := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour}[g(2)[0]]
		switch g(2)[0] {
		case 'd':
			at = now.AddDate(0, 0, n)
		case 'w':
			at = now.AddDate(0, 0, 7*n)
		default:
			at = now.Add(time.Duration(n) * unit)
		}
	} else {
		day, hm := g(3), g(4)
		if day == "" {
			hm, day = g(5), g(6)
		}
		hour, min := 9, 0
		if day == "tonight" {
			hour = 20
		}
		if hm != "" {
			if hour, min, ok = parseClock(hm); !ok {
				return at, s, false
			}
			if day == "tonight" && hour < 12 {
				hour += 12
			}
		}
		at = time.Date(now.Year(), now.Month(), now.Day(), hour, min, 0, 0, now.Location())
		switch {
		case day == "tomorrow":
			at = at.AddDate(0, 0, 1)
		case day == "" || day == "today" || day == "tonight":
			if !at.After(now) {
				if day != "" {
					return at, s, false
				}
				at = at.AddDate(0, 0, 1)
			}
		default:
			name, next := strings.CutPrefix(day, "next ")
			d := (int(weekdays[name[:3]]) - int(now.Weekday()) + 7) % 7
			if d == 0 && (next || !at.After(now)) {
				d = 7
			}
			at = at.AddDate(0, 0, d)
		}
	}
	rest = strings.TrimSpace(strings.TrimSpace(s[:m[0]]) + " " + strings.TrimSpace(s[m[1]:]))
	return at, rest, true
}

func parseClock(s string) (hour, min int, ok bool) {
	switch s {
	case "noon":
		return 12, 0, true
	case "midnight":
		return 0, 0, true
	}
	s = strings.ReplaceAll(s, " ", "")
	half := ""
	if strings.HasSuffix(s, "am") || strings.HasSuffix(s, "pm") {
		s, half = s[:len(s)-2], s[len(s)-2:]
	}
	h, m, _ := strings.Cut(s, ":")
	hour, _ = strconv.Atoi(h)
	min, _ = strconv.Atoi(m)
	if min > 59 || hour > 23 || (half != "" && (hour < 1 || hour > 12)) {
		return 0, 0, false
	}
	if half != "" {
		hour %= 12
		if half == "pm" {
			hour += 12
		}
	}
	return hour, min, true
}
