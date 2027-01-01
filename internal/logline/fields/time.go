// Package fields understands log lines: when they were written, which form they
// have, and what stands in them (LOG-04). It reads hostile text: everything
// here takes a time that grows with the length of the line and nothing else.
package fields

import (
	"strconv"
	"strings"
	"time"
)

// Moment is a time as a line states it. Zoned is false if the line names no
// zone; then T is counted in the zone that the reader has assumed.
type Moment struct {
	T     time.Time
	Zoned bool
	// From and To are its place in the line.
	From, To int
}

const lookFor = 300 // bytes at the beginning in which a time is searched

var months = map[string]time.Month{"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6, "Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12}

func digit(c byte) bool { return c >= '0' && c <= '9' }

// num reads exactly n digits.
func num(s string, i, n int) (int, bool) {
	if i < 0 || i+n > len(s) {
		return 0, false
	}
	v := 0
	for k := i; k < i+n; k++ {
		if !digit(s[k]) {
			return 0, false
		}
		v = v*10 + int(s[k]-'0')
	}
	return v, true
}

// clock reads 15:04:05 with a fraction and a zone behind it.
func clock(s string, i int) (h, m, sec, ns, end int, ok bool) {
	h, a := num(s, i, 2)
	m, b := num(s, i+3, 2)
	sec, c := num(s, i+6, 2)
	if !a || !b || !c || s[i+2] != ':' || s[i+5] != ':' || h > 23 || m > 59 || sec > 60 {
		return 0, 0, 0, 0, 0, false
	}
	end = i + 8
	if end+1 < len(s) && (s[end] == '.' || s[end] == ',') && digit(s[end+1]) {
		end++
		unit := 100_000_000
		for end < len(s) && digit(s[end]) {
			ns += int(s[end]-'0') * unit
			unit /= 10
			end++
		}
	}
	return h, m, sec, ns, end, true
}

// zone reads Z, UTC, GMT, +02, +0200 or +02:00, with one space before it.
func zone(s string, i int) (*time.Location, int) {
	j := i
	if j < len(s) && s[j] == ' ' {
		j++
	}
	if j >= len(s) {
		return nil, i
	}
	for _, n := range []string{"UTC", "GMT", "Z"} {
		if strings.HasPrefix(s[j:], n) && (j+len(n) == len(s) || !letter(s[j+len(n)])) {
			return time.UTC, j + len(n)
		}
	}
	if s[j] != '+' && s[j] != '-' {
		return nil, i
	}
	h, ok := num(s, j+1, 2)
	if !ok || h > 14 {
		return nil, i
	}
	end, min := j+3, 0
	k := end
	if k < len(s) && s[k] == ':' {
		k++
	}
	if m, ok := num(s, k, 2); ok && m < 60 {
		min, end = m, k+2
	} else if j > i { // " -5 " is no zone
		return nil, i
	}
	if end < len(s) && digit(s[end]) {
		return nil, i
	}
	off := h*3600 + min*60
	if s[j] == '-' {
		off = -off
	}
	return time.FixedZone("", off), end
}

func letter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// Time finds the time of a line. loc is the zone for lines that name none, and
// near a moment close to which the line was written, for forms without a year.
func Time(s string, loc *time.Location, near time.Time) (Moment, bool) {
	if loc == nil {
		loc = time.UTC
	}
	if len(s) > lookFor {
		s = s[:lookFor]
	}
	if strings.HasPrefix(strings.TrimLeft(s, " "), "{") {
		if m, ok := inJSON(s, loc); ok {
			return m, true
		}
	}
	make := func(from, y int, mo time.Month, d, at int) (Moment, bool) {
		h, mi, sec, ns, end, ok := clock(s, at)
		if !ok || mo < 1 || mo > 12 || d < 1 || d > 31 {
			return Moment{}, false
		}
		z, zend := zone(s, end)
		if z != nil {
			end, loc = zend, z
		}
		if y == 0 { // the year in which it lies closest
			y = near.In(loc).Year()
			if time.Date(y, mo, d, h, mi, sec, ns, loc).After(near.Add(48 * time.Hour)) {
				y--
			}
		}
		if y < 1971 || y > 2200 {
			return Moment{}, false
		}
		t := time.Date(y, mo, d, h, mi, sec, ns, loc)
		if t.Day() != d && sec < 60 { // 31 February, or an hour that does not exist
			return Moment{}, false
		}
		return Moment{T: t, Zoned: z != nil, From: from, To: end}, true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if digit(c) && (i == 0 || !digit(s[i-1])) {
			// 2026-12-27T10:00:00 and 2026/12/27 10:00:00
			if y, ok := num(s, i, 4); ok && i+19 <= len(s) && (s[i+4] == '-' || s[i+4] == '/') && s[i+7] == s[i+4] && (s[i+10] == 'T' || s[i+10] == ' ') {
				mo, a := num(s, i+5, 2)
				d, b := num(s, i+8, 2)
				if a && b {
					if m, ok := make(i, y, time.Month(mo), d, i+11); ok {
						return m, true
					}
				}
			}
			// 27/Dec/2026:10:00:00 +0000 and 27 Dec 2026 10:00:00
			if d, ok := num(s, i, 2); ok && i+20 <= len(s) && (s[i+2] == '/' || s[i+2] == ' ' || s[i+2] == '-') && s[i+6] == s[i+2] && (s[i+11] == ':' || s[i+11] == ' ') {
				if mo := months[s[i+3:i+6]]; mo != 0 {
					if y, ok := num(s, i+7, 4); ok {
						if m, ok := make(i, y, mo, d, i+12); ok {
							return m, true
						}
					}
				}
			}
			continue
		}
		// Dec 27 10:00:00 of syslog, and Sun Dec 27 10:00:00.000000 2026 of Apache
		if c >= 'A' && c <= 'S' && i+15 <= len(s) && (i == 0 || !letter(s[i-1])) && s[i+3] == ' ' {
			mo := months[s[i:i+3]]
			if mo == 0 {
				continue
			}
			at := i + 4
			if s[at] == ' ' {
				at++
			}
			d, ok := num(s, at, 2)
			n := 2
			if !ok {
				if d, ok = num(s, at, 1); !ok {
					continue
				}
				n = 1
			}
			if at+n >= len(s) || s[at+n] != ' ' {
				continue
			}
			if m, ok := make(i, 0, mo, d, at+n+1); ok {
				if y, ok := num(s, m.To+1, 4); ok && !m.Zoned && s[m.To] == ' ' && y > 1970 && y < 2200 {
					t := m.T
					m.T, m.To = time.Date(y, t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc), m.To+5
				}
				return m, true
			}
		}
	}
	// E1227 10:00:00.000000 as Kubernetes writes it.
	if len(s) > 14 && strings.IndexByte("IWEF", s[0]) >= 0 && s[5] == ' ' {
		mo, a := num(s, 1, 2)
		d, b := num(s, 3, 2)
		if a && b {
			return make(0, 0, time.Month(mo), d, 6)
		}
	}
	// 1700000000.123 at the beginning, as Squid, auditd or ts=… write it.
	for _, p := range []string{"", "ts=", "time=", "msg=audit("} {
		i := strings.Index(s, p)
		if i < 0 || p == "" && i > 0 {
			continue
		}
		if t, n, ok := epoch(s[i+len(p):]); ok {
			return Moment{T: t, Zoned: true, From: i + len(p), To: i + len(p) + n}, true
		}
	}
	return Moment{}, false
}

var jsonTimes = []string{`"time":`, `"ts":`, `"timestamp":`, `"@timestamp":`, `"datetime":`, `"date":`, `"t":`, `"asctime":`, `"eventTime":`}

func inJSON(s string, loc *time.Location) (Moment, bool) {
	for _, k := range jsonTimes {
		i := strings.Index(s, k)
		if i < 0 {
			continue
		}
		i += len(k)
		for i < len(s) && (s[i] == ' ' || s[i] == '"') {
			i++
		}
		if t, n, ok := epoch(s[i:]); ok {
			return Moment{T: t, Zoned: true, From: i, To: i + n}, true
		}
		v := s[i:]
		if e := strings.IndexByte(v, '"'); e >= 0 {
			v = v[:e]
		}
		if m, ok := Time(v, loc, time.Time{}); ok && m.T.Year() > 1971 {
			m.From, m.To = m.From+i, m.To+i
			return m, true
		}
	}
	return Moment{}, false
}

// epoch reads seconds, milliseconds, microseconds or nanoseconds since 1970.
func epoch(s string) (time.Time, int, bool) {
	n := 0
	for n < len(s) && n < 20 && digit(s[n]) {
		n++
	}
	v, err := strconv.ParseInt(s[:n], 10, 64)
	if err != nil || n < 10 {
		return time.Time{}, 0, false
	}
	var ns int64
	switch n {
	case 10:
		ns = v * 1e9
		if n+1 < len(s) && s[n] == '.' && digit(s[n+1]) {
			n++
			for unit := int64(1e8); n < len(s) && digit(s[n]); n++ {
				ns += int64(s[n]-'0') * unit
				unit /= 10
			}
		}
	case 13:
		ns = v * 1e6
	case 16:
		ns = v * 1e3
	case 19:
		ns = v
	default:
		return time.Time{}, 0, false
	}
	if n < len(s) && (letter(s[n]) || s[n] == '-' || s[n] == '/') {
		return time.Time{}, 0, false
	}
	if t := time.Unix(0, ns); t.Year() > 2000 && t.Year() < 2200 {
		return t, n, true
	}
	return time.Time{}, 0, false
}

// Zone compares a time without a zone with the moment at which it was written
// and finds the zone in between. sure is false if the two do not fit: then a
// person has to say it.
func Zone(stated, written time.Time) (loc *time.Location, sure bool) {
	// stated was read as if it were UTC.
	wall := time.Date(stated.Year(), stated.Month(), stated.Day(), stated.Hour(), stated.Minute(), stated.Second(), 0, time.UTC)
	diff := wall.Sub(written)
	step := 15 * time.Minute
	n := diff.Round(step)
	if off := (diff - n).Abs(); off > 2*time.Minute || n > 14*time.Hour || n < -12*time.Hour {
		return time.Local, false
	}
	// The zone of the server knows summer time, a bare difference does not.
	if _, off := written.In(time.Local).Zone(); time.Duration(off)*time.Second == n {
		return time.Local, true
	}
	if n == 0 {
		return time.UTC, true
	}
	return time.FixedZone("", int(n/time.Second)), true
}
