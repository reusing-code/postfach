// Package render makes the HTML body of an archived message safe to show:
// an allowlist sanitiser (bluemonday) removes scripts, event handlers,
// frames, forms, meta/base and dangerous CSS, and a second pass over the
// result handles images (inline cid: images become data: URIs, remote images
// are dropped unless the user opted in) and links.
package render

import (
	"encoding/base64"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// InlineImage is the decoded content of a cid: image.
type InlineImage struct {
	ContentType string
	Data        []byte
}

type Options struct {
	// AllowRemote keeps https: image sources (the per-message opt-in).
	AllowRemote bool
	// Inline maps Content-IDs (without <>) to their images.
	Inline map[string]InlineImage
}

type Result struct {
	HTML string
	// RemoteBlocked counts remote images that were removed.
	RemoteBlocked int
}

const (
	MaxInlineImage = 2 << 20
	MaxInlineTotal = 10 << 20
)

var cssProperties = []string{
	"color", "background-color", "font", "font-family", "font-size", "font-style", "font-weight", "line-height",
	"text-align", "text-decoration", "text-transform", "letter-spacing", "white-space", "vertical-align",
	"margin", "margin-top", "margin-right", "margin-bottom", "margin-left",
	"padding", "padding-top", "padding-right", "padding-bottom", "padding-left",
	"border", "border-top", "border-right", "border-bottom", "border-left", "border-color", "border-style", "border-width",
	"border-collapse", "border-spacing", "border-radius",
	"width", "max-width", "min-width", "height", "max-height", "min-height", "display", "list-style-type",
}

// safeCSSValue rejects values that load resources or run code.
func safeCSSValue(v string) bool {
	l := strings.ToLower(v)
	for _, bad := range []string{"url(", "expression", `\`, "@", "javascript:", "/*", "image-set(", "-moz-binding", "behavior"} {
		if strings.Contains(l, bad) {
			return false
		}
	}
	return true
}

var policy = newPolicy()

func newPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowStandardURLs()
	p.AllowURLSchemes("http", "https", "mailto", "cid")
	p.AllowRelativeURLs(false)
	p.AllowElements("a", "b", "i", "u", "em", "strong", "small", "big", "sub", "sup", "s", "strike", "font", "center",
		"blockquote", "pre", "code", "p", "br", "hr", "div", "span", "h1", "h2", "h3", "h4", "h5", "h6",
		"ul", "ol", "li", "dl", "dt", "dd", "table", "thead", "tbody", "tfoot", "tr", "td", "th", "caption", "col", "colgroup", "img")
	p.AllowAttrs("href").OnElements("a")
	p.AllowAttrs("src", "alt").OnElements("img")
	p.AllowAttrs("width", "height").Matching(regexp.MustCompile(`^[0-9]{1,4}(%|px)?$`)).OnElements("img", "table", "td", "th", "col", "colgroup")
	p.AllowAttrs("colspan", "rowspan").Matching(regexp.MustCompile(`^[0-9]{1,3}$`)).OnElements("td", "th")
	p.AllowAttrs("align", "valign").Matching(regexp.MustCompile(`^(?i)(left|right|center|justify|top|middle|bottom|baseline)$`)).
		OnElements("p", "div", "table", "tr", "td", "th", "thead", "tbody", "tfoot", "col", "colgroup", "img", "h1", "h2", "h3", "h4", "h5", "h6")
	p.AllowAttrs("bgcolor").Matching(regexp.MustCompile(`^#?[0-9a-zA-Z]{1,20}$`)).OnElements("table", "tr", "td", "th", "body")
	p.AllowAttrs("border", "cellpadding", "cellspacing").Matching(regexp.MustCompile(`^[0-9]{1,3}$`)).OnElements("table")
	p.AllowAttrs("color").Matching(regexp.MustCompile(`^#?[0-9a-zA-Z]{1,20}$`)).OnElements("font")
	p.AllowAttrs("face").Matching(regexp.MustCompile(`^[\w ,'"-]{1,100}$`)).OnElements("font")
	p.AllowAttrs("size").Matching(regexp.MustCompile(`^[+-]?[0-9]$`)).OnElements("font")
	p.AllowAttrs("dir").Matching(regexp.MustCompile(`^(?i)(ltr|rtl|auto)$`)).Globally()
	p.AllowAttrs("lang").Matching(regexp.MustCompile(`^[a-zA-Z-]{1,20}$`)).Globally()
	p.AllowAttrs("title").Globally()
	p.AllowStyles(cssProperties...).MatchingHandler(safeCSSValue).Globally()
	p.RequireNoReferrerOnLinks(true)
	p.RequireNoFollowOnLinks(false)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.SkipElementsContent("script", "style", "title", "head", "noscript", "template", "iframe", "object", "svg", "math")
	return p
}

// Sanitize returns safe HTML for the message view.
func Sanitize(src string, opts Options) Result {
	clean := policy.Sanitize(src)
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(clean), body)
	if err != nil {
		return Result{HTML: html.EscapeString(clean)}
	}
	pass := postPass{opts: opts}
	var b strings.Builder
	for _, n := range nodes {
		pass.walk(n)
		if err := html.Render(&b, n); err != nil {
			return Result{}
		}
	}
	return Result{HTML: b.String(), RemoteBlocked: pass.blocked}
}

type postPass struct {
	opts       Options
	blocked    int
	inlineUsed int
}

func (p *postPass) walk(n *html.Node) {
	if n.Type == html.ElementNode {
		switch n.DataAtom {
		case atom.Img:
			p.image(n)
		case atom.A:
			link(n)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.walk(c)
	}
}

func getAttr(n *html.Node, key string) (string, int) {
	for i, a := range n.Attr {
		if a.Namespace == "" && strings.EqualFold(a.Key, key) {
			return a.Val, i
		}
	}
	return "", -1
}

func removeAttr(n *html.Node, i int) {
	n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
}

func (p *postPass) image(n *html.Node) {
	src, i := getAttr(n, "src")
	if i < 0 {
		return
	}
	l := strings.ToLower(strings.TrimSpace(src))
	switch {
	case strings.HasPrefix(l, "cid:"):
		if uri, ok := p.inline(strings.Trim(strings.TrimSpace(src)[4:], "<>")); ok {
			n.Attr[i].Val = uri
			return
		}
		removeAttr(n, i)
	case strings.HasPrefix(l, "https:") && p.opts.AllowRemote:
		return
	default:
		removeAttr(n, i)
		p.blocked++
	}
}

func (p *postPass) inline(cid string) (string, bool) {
	img, ok := p.opts.Inline[cid]
	if !ok {
		return "", false
	}
	ct := strings.ToLower(strings.TrimSpace(img.ContentType))
	if !strings.HasPrefix(ct, "image/") || ct == "image/svg+xml" || strings.ContainsAny(ct, ";, ") {
		return "", false
	}
	if len(img.Data) > MaxInlineImage || p.inlineUsed+len(img.Data) > MaxInlineTotal {
		return "", false
	}
	p.inlineUsed += len(img.Data)
	return "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(img.Data), true
}

// link makes every link open in a new tab without referrer or opener.
func link(n *html.Node) {
	for _, key := range []string{"target", "rel"} {
		if _, i := getAttr(n, key); i >= 0 {
			removeAttr(n, i)
		}
	}
	if _, i := getAttr(n, "href"); i < 0 {
		return
	}
	n.Attr = append(n.Attr, html.Attribute{Key: "target", Val: "_blank"}, html.Attribute{Key: "rel", Val: "noopener noreferrer"})
}
