// Package cron reads the five-field cron expressions of the scheduled checks and tells when they fire next.
package cron

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed expression: minute, hour, day of month, month and day of week.
type Schedule struct {
	minute, hour, dom, month, dow uint64 // bit n is set when the field matches n
	// domAny and dowAny say the field starts with "*". When neither does, a day matches when either field does, as
	// cron has it.
	domAny, dowAny bool
}

// field is the range of one field and the names its values go by.
type field struct {
	name     string
	min, max int
	names    []string // names[i] is min+i
}

var fields = [5]field{
	{name: "minute", min: 0, max: 59},
	{name: "hour", min: 0, max: 23},
	{name: "day of month", min: 1, max: 31},
	{name: "month", min: 1, max: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{name: "day of week", min: 0, max: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

// horizon bounds the search for the next time in years: February 29 is at most 8 years away.
const horizon = 9

// Parse reads an expression of five fields separated by spaces. A field is "*", a value, a range (a-b) or a list of
// them (a,b-c); "/n" after "*" or a range takes every n-th value. Months and days of the week may be named by their
// first three letters, and Sunday is 0 or 7. An expression that never fires, such as February 30, is an error.
func Parse(expr string) (*Schedule, error) {
	parts := strings.Fields(expr)
	if len(parts) != len(fields) {
		return nil, fmt.Errorf("needs 5 fields (minute hour day-of-month month day-of-week), got %d", len(parts))
	}
	var bits [5]uint64
	for i, f := range fields {
		b, err := f.parse(parts[i])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		bits[i] = b
	}
	s := &Schedule{minute: bits[0], hour: bits[1], dom: bits[2], month: bits[3], dow: bits[4],
		domAny: strings.HasPrefix(parts[2], "*"), dowAny: strings.HasPrefix(parts[4], "*")}
	if has(s.dow, 7) {
		s.dow |= 1 // 7 is Sunday, too
	}
	if s.Next(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero() {
		return nil, errors.New("never fires: no month has such a day")
	}
	return s, nil
}

func (f field) parse(s string) (uint64, error) {
	var bits uint64
	for _, item := range strings.Split(s, ",") {
		span, stepText, stepped := strings.Cut(item, "/")
		lo, hi := f.min, f.max
		if span != "*" {
			from, to, ranged := strings.Cut(span, "-")
			var err error
			if lo, err = f.value(from); err != nil {
				return 0, err
			}
			hi = lo
			if ranged {
				if hi, err = f.value(to); err != nil {
					return 0, err
				}
			} else if stepped {
				return 0, fmt.Errorf("%q: a step needs * or a range before it", item)
			}
			if hi < lo {
				return 0, fmt.Errorf("%q: the range ends before it starts", item)
			}
		}
		step := 1
		if stepped {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("%q: the step must be a number of at least 1", item)
			}
			step = n
		}
		for v := lo; v <= hi; v += step {
			bits |= 1 << v
		}
	}
	return bits, nil
}

func (f field) value(s string) (int, error) {
	for i, n := range f.names {
		if strings.EqualFold(s, n) {
			return f.min + i, nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < f.min || n > f.max {
		return 0, fmt.Errorf("%q is not a value from %d to %d", s, f.min, f.max)
	}
	return n, nil
}

func has(bits uint64, n int) bool { return bits&(1<<n) != 0 }

func (s *Schedule) day(t time.Time) bool {
	if !has(s.month, int(t.Month())) {
		return false
	}
	dom, dow := has(s.dom, t.Day()), has(s.dow, int(t.Weekday()))
	if s.domAny || s.dowAny {
		return dom && dow
	}
	return dom || dow
}

// Next returns the first time after t that the schedule names, on the clock of t's location, or the zero time when
// there is none. A time the clock skips when summer time starts moves by the length of the skip, and a time it shows
// twice when summer time ends counts once.
func (s *Schedule) Next(t time.Time) time.Time {
	loc := t.Location()
	y, m, d := t.Date()
	for i := 0; i < horizon*366; i++ {
		// Noon exists on every day, whatever the clock does at night.
		if !s.day(time.Date(y, m, d+i, 12, 0, 0, 0, loc)) {
			continue
		}
		for h := 0; h < 24; h++ {
			if !has(s.hour, h) {
				continue
			}
			for min := 0; min < 60; min++ {
				if !has(s.minute, min) {
					continue
				}
				if at := time.Date(y, m, d+i, h, min, 0, 0, loc); at.After(t) {
					return at
				}
			}
		}
	}
	return time.Time{}
}
