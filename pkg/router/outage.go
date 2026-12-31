package router

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/app2it/app2it/pkg/models"
)

// A host out of service keeps its route value behind a prefix, which the edge
// function answers without calling the app: "m:<back at, Unix seconds>:<reason,
// percent-encoded>:" for maintenance, and "d:::" for a disabled app. The
// reason for disabling an app isn't shown to visitors, so it isn't here.
var outagePattern = regexp.MustCompile(`^(?:m:[0-9]*:[^:]*:|d:::)`)

// outagePrefix is the prefix of a host's route value, or "" in service.
// Maintenance covers the live address only, so a builder can still try a
// release at its private one.
func outagePrefix(p *models.Project, private bool) string {
	switch {
	case p.Disabled != nil:
		return "d:::"
	case p.Maintenance != nil && !private:
		back := ""
		if p.Maintenance.BackAt != nil {
			back = strconv.FormatInt(p.Maintenance.BackAt.Unix(), 10)
		}
		// JavaScript's decodeURIComponent doesn't read "+" as a space.
		return "m:" + back + ":" + strings.ReplaceAll(url.QueryEscape(p.Maintenance.Reason), "+", "%20") + ":"
	}
	return ""
}

// inService is a route value without its outage prefix.
func inService(value string) string {
	return value[len(outagePattern.FindString(value)):]
}
