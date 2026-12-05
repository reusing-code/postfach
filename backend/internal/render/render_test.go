package render

import (
	"strings"
	"testing"
)

func TestSanitizeRemovesDangerousContent(t *testing.T) {
	tests := map[string]struct {
		in        string
		forbidden []string
		keep      []string
	}{
		"script":           {`<p>hi</p><script>alert(1)</script>`, []string{"<script", "alert"}, []string{"<p>hi</p>"}},
		"event handlers":   {`<img src="cid:x" onerror="alert(1)"><div onclick="x()" onmouseover="y()">d</div>`, []string{"onerror", "onclick", "onmouseover", "alert"}, []string{"d</div>"}},
		"javascript href":  {`<a href="javascript:alert(1)">x</a><a href="JaVaScRiPt:alert(2)">y</a>`, []string{"javascript", "alert", "href"}, []string{"xy"}},
		"vbscript/data":    {`<a href="vbscript:x">a</a><a href="data:text/html,<script>">b</a>`, []string{"vbscript", "data:"}, nil},
		"iframe":           {`<iframe src="https://evil.example/"></iframe>after`, []string{"iframe", "evil"}, []string{"after"}},
		"object and embed": {`<object data="x.swf"><param name="a"></object><embed src="y.swf">`, []string{"object", "embed", "param", "swf"}, nil},
		"form":             {`<form action="https://evil.example/"><input name="p" type="password"><button>go</button></form>`, []string{"<form", "<input", "<button", "evil"}, nil},
		"meta refresh":     {`<meta http-equiv="refresh" content="0;url=https://evil.example/">x`, []string{"meta", "refresh", "evil"}, []string{"x"}},
		"base":             {`<base href="https://evil.example/"><a href="/x">x</a>`, []string{"<base", "evil"}, nil},
		"link stylesheet":  {`<link rel="stylesheet" href="https://evil.example/x.css">`, []string{"<link", "evil"}, nil},
		"style element":    {`<style>@import url(https://evil.example/x.css); body{color:red}</style>text`, []string{"<style", "@import", "evil"}, []string{"text"}},
		"css url":          {`<div style="background:url(https://evil.example/t.png);color:red">x</div>`, []string{"url(", "evil"}, nil},
		"css bg image":     {`<div style="background-image: url('https://evil.example/t.png')">x</div>`, []string{"url(", "evil"}, nil},
		"css expression":   {`<div style="width:expression(alert(1))">x</div>`, []string{"expression", "alert"}, nil},
		"css escaped url":  {`<div style="background-color:\75 rl(https://evil.example/t.png)">x</div>`, []string{"evil", `\75`}, nil},
		"svg":              {`<svg onload="alert(1)"><script>alert(2)</script></svg>after`, []string{"svg", "alert"}, []string{"after"}},
		"background attr":  {`<table background="https://evil.example/bg.png"><tr><td>x</td></tr></table>`, []string{"evil", "background="}, []string{"<td>x</td>"}},
		"srcset":           {`<img src="cid:x" srcset="https://evil.example/a.png 2x">`, []string{"srcset", "evil"}, nil},
		"comment tricks":   {`<!--<script>alert(1)</script>--><p>ok</p>`, []string{"<script", "alert"}, []string{"<p>ok</p>"}},
		"keeps formatting": {`<table border="1" cellpadding="2"><tr><td colspan="2" style="color:#336699;font-weight:bold">cell</td></tr></table><h2>Title</h2><ul><li>x</li></ul>`, nil,
			[]string{`border="1"`, `colspan="2"`, `color: #336699`, "<h2>Title</h2>", "<li>x</li>"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := strings.ToLower(Sanitize(tt.in, Options{}).HTML)
			for _, f := range tt.forbidden {
				if strings.Contains(got, strings.ToLower(f)) {
					t.Errorf("output contains %q: %s", f, got)
				}
			}
			for _, k := range tt.keep {
				if !strings.Contains(got, strings.ToLower(k)) {
					t.Errorf("output lacks %q: %s", k, got)
				}
			}
		})
	}
}

func TestRemoteImages(t *testing.T) {
	in := `<img src="https://tracker.example/pixel.gif"><img src="http://plain.example/a.png" alt="a"><img src="//proto.example/x.png"><p>text</p>`
	r := Sanitize(in, Options{})
	if strings.Contains(r.HTML, "tracker.example") || strings.Contains(r.HTML, "plain.example") || strings.Contains(r.HTML, "proto.example") {
		t.Errorf("remote source kept: %s", r.HTML)
	}
	if r.RemoteBlocked != 2 || !strings.Contains(r.HTML, `alt="a"`) {
		t.Errorf("blocked = %d, html %s", r.RemoteBlocked, r.HTML)
	}

	opted := Sanitize(in, Options{AllowRemote: true})
	if !strings.Contains(opted.HTML, `src="https://tracker.example/pixel.gif"`) {
		t.Errorf("opt-in dropped the https image: %s", opted.HTML)
	}
	if strings.Contains(opted.HTML, "plain.example") || opted.RemoteBlocked != 1 {
		t.Errorf("opt-in kept plain http (blocked %d): %s", opted.RemoteBlocked, opted.HTML)
	}
}

func TestInlineImages(t *testing.T) {
	png := []byte("\x89PNG fake")
	opts := Options{Inline: map[string]InlineImage{
		"logo@example.com": {ContentType: "image/png", Data: png},
		"svg@example.com":  {ContentType: "image/svg+xml", Data: []byte("<svg onload=alert(1)>")},
		"html@example.com": {ContentType: "text/html", Data: []byte("<script>")},
		"big@example.com":  {ContentType: "image/png", Data: make([]byte, MaxInlineImage+1)},
	}}
	r := Sanitize(`<img src="cid:logo@example.com"><img src="CID:<logo@example.com>"><img src="cid:svg@example.com"><img src="cid:html@example.com"><img src="cid:big@example.com"><img src="cid:unknown">`, opts)
	if strings.Count(r.HTML, `src="data:image/png;base64,iVBORyBmYWtl"`) != 2 {
		t.Errorf("cid images not inlined: %s", r.HTML)
	}
	if strings.Contains(r.HTML, "svg") || strings.Contains(r.HTML, "text/html") || strings.Count(r.HTML, "src=") != 2 {
		t.Errorf("unsafe or oversized inline image kept: %s", r.HTML)
	}
	if r.RemoteBlocked != 0 {
		t.Errorf("cid images counted as remote: %d", r.RemoteBlocked)
	}

	total := Options{Inline: map[string]InlineImage{}}
	var b strings.Builder
	for i := range 6 {
		cid := string(rune('a'+i)) + "@x"
		total.Inline[cid] = InlineImage{ContentType: "image/jpeg", Data: make([]byte, MaxInlineImage)}
		b.WriteString(`<img src="cid:` + cid + `">`)
	}
	if got := strings.Count(Sanitize(b.String(), total).HTML, "data:image/jpeg"); got != MaxInlineTotal/MaxInlineImage {
		t.Errorf("inlined %d images, want the total cap", got)
	}
}

func TestLinks(t *testing.T) {
	r := Sanitize(`<a href="https://example.com/x" target="_self" rel="opener">x</a><a href="mailto:a@example.com">m</a><a name="anchor">n</a>`, Options{})
	if strings.Count(r.HTML, `target="_blank" rel="noopener noreferrer"`) != 2 || strings.Contains(r.HTML, "_self") || strings.Contains(r.HTML, `"opener"`) {
		t.Errorf("links = %s", r.HTML)
	}
}
