package logger

import (
	"regexp"
	"time"
)

// StampLayout is how each line of a stored build log starts, in UTC.
const StampLayout = "2006-01-02T15:04:05Z"

var stamp = regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ `)

// LocalTimes shows a build log's line times as the time of day in loc.
func LocalTimes(text string, loc *time.Location) string {
	return stamp.ReplaceAllStringFunc(text, func(s string) string {
		t, err := time.Parse(StampLayout, s[:len(s)-1])
		if err != nil {
			return s
		}
		return t.In(loc).Format("15:04:05 ")
	})
}
