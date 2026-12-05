package render

import (
	"math/rand/v2"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

var forbiddenElements = map[string]bool{
	"script": true, "iframe": true, "frame": true, "frameset": true, "object": true, "embed": true, "applet": true,
	"form": true, "input": true, "button": true, "textarea": true, "select": true, "meta": true, "base": true,
	"link": true, "style": true, "svg": true, "math": true, "template": true, "noscript": true, "video": true, "audio": true,
}

// assertSafe re-parses the sanitised output the way a browser would and
// checks it structurally, so encoding tricks cannot hide from substring checks.
func assertSafe(t *testing.T, in, out string, allowRemote bool) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(out))
	if err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if forbiddenElements[n.Data] {
				t.Errorf("input %q: element <%s> survived in %q", in, n.Data, out)
			}
			for _, a := range n.Attr {
				key, val := strings.ToLower(a.Key), strings.ToLower(strings.TrimSpace(a.Val))
				switch {
				case strings.HasPrefix(key, "on"):
					t.Errorf("input %q: event handler %s survived", in, key)
				case key == "href":
					if !strings.HasPrefix(val, "http://") && !strings.HasPrefix(val, "https://") && !strings.HasPrefix(val, "mailto:") && !strings.HasPrefix(val, "cid:") {
						t.Errorf("input %q: href %q survived", in, a.Val)
					}
				case key == "src":
					if !strings.HasPrefix(val, "data:image/") && !(allowRemote && strings.HasPrefix(val, "https://")) {
						t.Errorf("input %q: src %q survived (allowRemote=%v)", in, a.Val, allowRemote)
					}
					if strings.HasPrefix(val, "data:image/svg") {
						t.Errorf("input %q: svg data URI survived", in)
					}
				case key == "style":
					for _, bad := range []string{"url(", "expression", "@import", "javascript", "\\"} {
						if strings.Contains(val, bad) {
							t.Errorf("input %q: style %q survived", in, a.Val)
						}
					}
				case key == "srcset" || key == "background" || key == "action" || key == "formaction" || key == "xlink:href" || key == "http-equiv":
					t.Errorf("input %q: attribute %s survived", in, key)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
}

var hostileHTML = []string{
	`<noscript><p title="</noscript><img src=x onerror=alert(1)>">`,
	`<svg><style><img src=x onerror=alert(1)></style></svg>`,
	`<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>`,
	`<form><math><mtext></form><form><mglyph><style></math><img src onerror=alert(1)>`,
	`<a href="jav&#x09;ascript:alert(1)">x</a>`,
	`<a href="&#106;&#97;&#118;&#97;&#115;&#99;&#114;&#105;&#112;&#116;&#58;alert(1)">x</a>`,
	`<a href="javascript&colon;alert(1)">x</a>`,
	`<a href=" javascript:alert(1)">x</a>`,
	`<a href="\x01javascript:alert(1)">x</a>`,
	`<a href="//evil.example/x">protocol-relative</a>`,
	`<a href="/relative">rel</a><img src="/relative.png">`,
	`<img src="http://evil.example/track.gif">`,
	`<img src="HTTPS://evil.example/track.gif">`,
	`<img src="//evil.example/track.gif">`,
	`<img src="data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+">`,
	`<img src="data:text/html,<script>alert(1)</script>">`,
	`<img src=x:alert(1) onerror=eval(src)>`,
	`<img """><script>alert(1)</script>">`,
	`<scr<script>ipt>alert(1)</scr</script>ipt>`,
	`<<script>alert(1)//<</script>`,
	`<iframe srcdoc="<script>alert(1)</script>"></iframe>`,
	`<object data="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg=="></object>`,
	`<div style="background:u\rl(https://evil.example/)">x</div>`,
	`<div style="background:URL(https://evil.example/)">x</div>`,
	`<div style="width: e&#x78;pression(alert(1))">x</div>`,
	`<div style="color:red;/**/background:url(https://evil.example/)">x</div>`,
	`<div style="behavior:url(x.htc);-moz-binding:url(x.xml#xss)">x</div>`,
	`<table background="javascript:alert(1)"><td background="https://evil.example/b.png">x</td></table>`,
	`<body onload=alert(1)><p>body</p></body>`,
	`<details open ontoggle=alert(1)>`,
	`<video><source onerror="alert(1)"></video>`,
	`<marquee onstart=alert(1)>x</marquee>`,
	`<isindex type=image src=1 onerror=alert(1)>`,
	`<a href="https://ok.example/" target="_self" rel="opener">ok</a>`,
	`<meta http-equiv="Content-Security-Policy" content="default-src *">`,
	`<base href="javascript:/a/-alert(1)///////"><a href=../>x</a>`,
	`<xmp><img src=x onerror=alert(1)></xmp>`,
	`<textarea><img src=x onerror=alert(1)></textarea>`,
	`<title><img src=x onerror=alert(1)></title>`,
	`<!--[if gte IE 4]><script>alert(1)</script><![endif]-->`,
	`<![CDATA[<script>alert(1)</script>]]>`,
	`<?xml version="1.0"?><script>alert(1)</script>`,
	`<img src="cid:missing@x" alt="missing inline">`,
	`<img src="cid:../../etc/passwd">`,
	"<img src=\"java\x00script:alert(1)\">",
	strings.Repeat("<div>", 20000) + "deep" + strings.Repeat("</div>", 20000),
	strings.Repeat(`<a href="https://x.example/">`, 5000),
}

func TestSanitizeHostileHTML(t *testing.T) {
	for _, allowRemote := range []bool{false, true} {
		for _, in := range hostileHTML {
			out := Sanitize(in, Options{AllowRemote: allowRemote}).HTML
			assertSafe(t, in, out, allowRemote)
			if strings.Contains(strings.ToLower(out), "alert(") && strings.Contains(strings.ToLower(out), "<") &&
				(strings.Contains(strings.ToLower(out), "onerror") || strings.Contains(strings.ToLower(out), "<script")) {
				t.Errorf("input %q: executable-looking output %q", in, out)
			}
		}
	}
}

func TestSanitizeIsStableOnItsOwnOutput(t *testing.T) {
	for _, in := range hostileHTML {
		once := Sanitize(in, Options{}).HTML
		assertSafe(t, once, Sanitize(once, Options{}).HTML, false)
	}
}

// TestSanitizeRandomFragments glues hostile fragments together at random;
// the output must always be structurally safe.
func TestSanitizeRandomFragments(t *testing.T) {
	frags := []string{"<", ">", `"`, "'", "=", "/", "<!--", "-->", "<script>", "</script>", "<style>", "</style>", "<svg>", "<math>",
		"<noscript>", "</noscript>", "<img src=x ", "onerror=alert(1)", "<a href=", "javascript:", "&#x6A;", "<p title=\"", "<template>",
		"<table>", "<td background=", "https://evil.example/", "url(", "style=", "<iframe>", "<xmp>", "<![CDATA[", "]]>", "cid:a", "\x00", " "}
	rng := rand.New(rand.NewPCG(7, 11))
	for range 3000 {
		var sb strings.Builder
		for range 1 + rng.IntN(25) {
			sb.WriteString(frags[rng.IntN(len(frags))])
		}
		in := sb.String()
		allowRemote := rng.IntN(2) == 0
		assertSafe(t, in, Sanitize(in, Options{AllowRemote: allowRemote}).HTML, allowRemote)
	}
}
