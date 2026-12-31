package pages

import (
	"slices"
	"strings"
	"testing"
)

func TestTooLarge(t *testing.T) {
	for over, want := range map[int64]string{
		-1: "", 0: "", 1: "is 1 byte over the 10 MB limit", 19: "is 19 bytes over the 10 MB limit", 49_000: "is 49 KB over the 10 MB limit",
		2_400_000: "is 12.4 MB; the limit is 10 MB",
	} {
		if got := TooLarge(MaxBytes + over); got != want {
			t.Errorf("%d over: %q, want %q", over, got, want)
		}
	}
}

func TestLocalFiles(t *testing.T) {
	for name, c := range map[string]struct {
		html string
		want []string
	}{
		"files": {`<!doctype html><link rel=stylesheet href="style.css"><script src="./app.js?v=2"></script><img src='img/a.png' srcset="img/a.png 1x, img/b.png 2x"><IMG SRC=img/a.png><video poster="/p.jpg">`,
			[]string{"style.css", "app.js", "img/a.png", "img/b.png", "/p.jpg"}},
		"links":          {`<a href="about.html#team">About</a><a href="/">Home</a><a href="#top">Top</a><a href="?tab=2">Tab</a><a href="mailto:a@b.c">Mail</a>`, []string{"about.html"}},
		"styles":         {`<style>@import "base.css"; body{background:url(bg.png)} i{fill:url(#g)} b{background:url("data:image/png;base64,AA==")}</style><p style="background: url('x.gif')">`, []string{"base.css", "bg.png", "x.gif"}},
		"self-contained": {`<script src="https://cdn.example/x.js"></script><img src="//cdn.example/x.png"><img src="data:image/gif;base64,R0lG"><img srcset="data:image/gif;base64,R0lG 1x"><script>const s='<img src="no.png">'</script><!-- <img src="no.png"> --><p>url(no.png)</p>`, nil},
		"templates":      {`<img src="{{ image }}"><a href="${link}">`, nil},
		"base":           {`<base href="https://example.com/"><img src="a.png">`, nil},
		"broken":         {`<img src="%zz"><img src="a.png"`, nil},
	} {
		if got := LocalFiles([]byte(c.html)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	var many strings.Builder
	for i := range 50 {
		many.WriteString("<img src=" + strings.Repeat("a", i+1) + ".png>")
	}
	if got := LocalFiles([]byte(many.String())); len(got) != maxLocalFiles {
		t.Errorf("%d files named, want %d", len(got), maxLocalFiles)
	}
}
