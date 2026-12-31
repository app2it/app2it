package pages

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// TooLarge says how far over the limit a file is, or "" when it fits.
func TooLarge(size int64) string {
	over := size - MaxBytes
	switch {
	case over <= 0:
		return ""
	case over == 1:
		return "is 1 byte over the 10 MB limit"
	case over < 1000:
		return fmt.Sprintf("is %d bytes over the 10 MB limit", over)
	case over < 1_000_000:
		return fmt.Sprintf("is %d KB over the 10 MB limit", over/1000)
	}
	return fmt.Sprintf("is %.1f MB; the limit is 10 MB", float64(size)/1e6)
}

// Validate refuses a file that can't be a page, with an *InvalidError. It
// doesn't look for broken tags: browsers cope with those.
func Validate(body []byte) error {
	if over := TooLarge(int64(len(body))); over != "" {
		return &InvalidError{"the file " + over}
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return &InvalidError{"the file isn't UTF-8 text; publish an HTML file"}
	}
	if start := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\ufeff"))); len(start) == 0 || start[0] != '<' {
		return &InvalidError{"the file doesn't look like HTML: it should start with a tag, such as <!doctype html>"}
	}
	return nil
}

// maxLocalFiles is how many missing files LocalFiles names.
const maxLocalFiles = 10

// fileAttributes name another file that an element loads or links to.
var fileAttributes = map[string][]string{
	"a": {"href"}, "audio": {"src"}, "embed": {"src"}, "iframe": {"src"}, "img": {"src", "srcset"}, "image": {"href", "xlink:href"},
	"input": {"src"}, "link": {"href"}, "object": {"data"}, "script": {"src"}, "source": {"src", "srcset"}, "track": {"src"},
	"video": {"src", "poster"},
}

var cssFile = regexp.MustCompile(`(?i)url\(\s*["']?([^"')]+)|@import\s+["']([^"']+)`)

// LocalFiles are the files a page refers to that aren't part of it, such as
// "chart.png", in order. A page is one file, so they will be missing. Files that
// a script loads can't be seen here.
func LocalFiles(body []byte) []string {
	var files []string
	add := func(ref string) {
		if name := localFile(ref); name != "" && len(files) < maxLocalFiles && !slices.Contains(files, name) {
			files = append(files, name)
		}
	}
	css := func(text string) {
		for _, m := range cssFile.FindAllStringSubmatch(text, -1) {
			add(m[1] + m[2])
		}
	}
	inStyle := false
	for z := html.NewTokenizer(bytes.NewReader(body)); ; {
		switch z.Next() {
		case html.ErrorToken:
			return files
		case html.TextToken:
			if inStyle {
				css(string(z.Text()))
			}
		case html.EndTagToken:
			inStyle = false
		case html.StartTagToken, html.SelfClosingTagToken:
			token := z.Token()
			inStyle = token.Data == "style"
			for _, a := range token.Attr {
				switch {
				case token.Data == "base" && a.Key == "href":
					// Every reference is relative to another address.
					if u, err := url.Parse(strings.TrimSpace(a.Val)); err == nil && u.Host != "" {
						return nil
					}
				case a.Key == "style":
					css(a.Val)
				case !slices.Contains(fileAttributes[token.Data], a.Key):
				case a.Key == "srcset":
					for candidate := range strings.SplitSeq(a.Val, ",") {
						if parts := strings.Fields(candidate); len(parts) > 0 && !strings.Contains(a.Val, "data:") {
							add(parts[0])
						}
					}
				default:
					add(a.Val)
				}
			}
		}
	}
}

// localFile is the file ref names on the page's own address, or "" for another
// site, embedded data, a place in this page, or a template's placeholder.
func localFile(ref string) string {
	ref = strings.TrimSpace(ref)
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "" || u.Host != "" || strings.ContainsAny(ref, "{}<>\n") {
		return ""
	}
	path := strings.TrimPrefix(u.Path, "./")
	if path == "" || path == "/" || strings.HasPrefix(path, "/_app2it/") {
		return ""
	}
	if len(path) > 80 {
		path = path[:80] + "…"
	}
	return path
}
