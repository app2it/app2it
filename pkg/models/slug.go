package models

import (
	"regexp"
	"strings"
)

// slugPattern matches DNS-label-safe project slugs, since slugs become subdomains.
var slugPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// reservedSlugs are subdomains app2it uses or may use for itself.
var reservedSlugs = map[string]bool{
	"www": true, "api": true, "app": true, "git": true, "admin": true, "dashboard": true,
	"docs": true, "status": true, "mail": true, "static": true, "assets": true, "cdn": true,
	"internal": true,
}

// ValidSlug reports whether slug is well formed as a repository and subdomain
// name. It does not check reserved words; see IsReservedSlug.
func ValidSlug(slug string) bool {
	return slugPattern.MatchString(slug)
}

// IsReservedSlug reports whether slug is held back for app2it's own use.
func IsReservedSlug(slug string) bool {
	return reservedSlugs[slug]
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

// DeriveSlug turns a project name into a slug candidate: lowercase, runs of
// other characters become "-", trimmed to 63 characters. The result may still
// be empty or reserved, so callers must validate it.
func DeriveSlug(name string) string {
	s := nonSlugChars.ReplaceAllString(strings.ToLower(name), "-")
	s = strings.Trim(s, "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	return s
}

// PageSuffix ends the slug of every page and of no app, so an address shows
// which of the two it is.
const PageSuffix = "-pg"

// MaxPageName is how long a page's name can be without PageSuffix.
const MaxPageName = 63 - len(PageSuffix)

// IsPageSlug reports whether slug is reserved for pages.
func IsPageSlug(slug string) bool { return strings.HasSuffix(slug, PageSuffix) }

// PageSlug is the slug of the page called name, which may already have the suffix.
func PageSlug(name string) string {
	if IsPageSlug(name) {
		return name
	}
	return name + PageSuffix
}

// TombstoneSlug is the slug a deleted project keeps, freeing the original. It
// contains "--", which new project slugs may not, so it never collides.
func TombstoneSlug(slug, projectID string) string {
	suffix := projectID
	if i := strings.LastIndexByte(projectID, '_'); i >= 0 {
		suffix = projectID[i+1:]
	}
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	s := slug
	if max := 63 - len("--deleted-") - len(suffix); len(s) > max {
		s = strings.TrimRight(s[:max], "-")
	}
	return s + "--deleted-" + suffix
}
