// Package cron parses five-field cron expressions (minute hour day-of-month
// month day-of-week, UTC) for scheduled jobs (DECISIONS.md D60).
package cron

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed expression: one bit set per allowed value.
type Schedule struct {
	minute, hour, dom, month, dow uint64
	// domStar/dowStar record "*" so that, as in cron, a restricted
	// day-of-month and day-of-week match when either does.
	domStar, dowStar bool
}

var aliases = map[string]string{
	"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@midnight": "0 0 * * *",
	"@weekly": "0 0 * * 0", "@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
}

// Parse reads an expression such as "*/15 * * * *", "0 3 * * 1-5" or "@daily".
func Parse(expr string) (Schedule, error) {
	expr = strings.TrimSpace(expr)
	if a, ok := aliases[expr]; ok {
		expr = a
	}
	f := strings.Fields(expr)
	if len(f) != 5 {
		return Schedule{}, fmt.Errorf("cron schedule %q needs five fields: minute hour day-of-month month day-of-week", expr)
	}
	var s Schedule
	var err error
	if s.minute, err = field(f[0], 0, 59); err != nil {
		return s, fmt.Errorf("minute: %w", err)
	}
	if s.hour, err = field(f[1], 0, 23); err != nil {
		return s, fmt.Errorf("hour: %w", err)
	}
	if s.dom, err = field(f[2], 1, 31); err != nil {
		return s, fmt.Errorf("day of month: %w", err)
	}
	if s.month, err = field(f[3], 1, 12); err != nil {
		return s, fmt.Errorf("month: %w", err)
	}
	if s.dow, err = field(strings.ReplaceAll(f[4], "7", "0"), 0, 6); err != nil {
		return s, fmt.Errorf("day of week: %w", err)
	}
	s.domStar, s.dowStar = f[2] == "*", f[4] == "*"
	return s, nil
}

func field(spec string, lo, hi int) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(spec, ",") {
		rangePart, stepPart, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepPart)
			if err != nil || n <= 0 {
				return 0, fmt.Errorf("invalid step %q", stepPart)
			}
			step = n
		}
		start, end := lo, hi
		switch {
		case rangePart == "*":
		case strings.Contains(rangePart, "-"):
			a, b, _ := strings.Cut(rangePart, "-")
			var err1, err2 error
			start, err1 = strconv.Atoi(a)
			end, err2 = strconv.Atoi(b)
			if err1 != nil || err2 != nil || start > end {
				return 0, fmt.Errorf("invalid range %q", rangePart)
			}
		default:
			n, err := strconv.Atoi(rangePart)
			if err != nil {
				return 0, fmt.Errorf("invalid value %q", rangePart)
			}
			start, end = n, n
			if hasStep {
				end = hi
			}
		}
		if start < lo || end > hi {
			return 0, fmt.Errorf("%q is outside %d-%d", part, lo, hi)
		}
		for v := start; v <= end; v += step {
			bits |= 1 << uint(v)
		}
	}
	if bits == 0 {
		return 0, errors.New("matches nothing")
	}
	return bits, nil
}

// Next returns the first matching minute strictly after t, in UTC. It gives
// up (zero time) after five years, e.g. for "0 0 31 2 *".
func (s Schedule) Next(t time.Time) time.Time {
	t = t.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		switch {
		case s.month&(1<<uint(t.Month())) == 0:
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !s.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case s.hour&(1<<uint(t.Hour())) == 0:
			t = t.Truncate(time.Hour).Add(time.Hour)
		case s.minute&(1<<uint(t.Minute())) == 0:
			t = t.Add(time.Minute)
		default:
			return t
		}
	}
	return time.Time{}
}

func (s Schedule) dayMatches(t time.Time) bool {
	dom := s.dom&(1<<uint(t.Day())) != 0
	dow := s.dow&(1<<uint(t.Weekday())) != 0
	if s.domStar || s.dowStar {
		return dom && dow
	}
	return dom || dow
}
