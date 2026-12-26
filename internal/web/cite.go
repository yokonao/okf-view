package web

import (
	"io"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"

	"github.com/yokonao/okf-view/internal/okf"
)

// citeRe matches a body's reference to sources by id, a convention of these
// bundles rather than of OKF: "（source: a, b）".
var citeRe = regexp.MustCompile(`（source:[ \t]*([^\s,（）]+(?:[ \t]*,[ \t]*[^\s,（）]+)*)[ \t]*）`)

var kindCite = ast.NewNodeKind("Cite")

type citeNode struct {
	ast.BaseInline
	Sources []sourceJSON
}

func (n *citeNode) Kind() ast.NodeKind { return kindCite }

func (n *citeNode) Dump(_ []byte) *ast.NodeDump { return ast.NewNodeDump(n, nil) }

func newCiteNode() *citeNode {
	n := &citeNode{}
	n.Init(n)
	return n
}

type sourceJSON struct {
	ID       string `json:"id,omitempty"`
	Title    string `json:"title"`
	Resource string `json:"resource,omitempty"`
	// Href is empty for a source without a resource or one missing from the bundle.
	Href   string `json:"href,omitempty"`
	Broken bool   `json:"broken,omitempty"`
}

func sources(b *okf.Bundle, c *okf.Concept) []sourceJSON {
	var out []sourceJSON
	for _, s := range c.Sources {
		out = append(out, reference(b, c.ID, s))
	}
	return out
}

// reference is s, from the concept fromID, with where the UI shows its resource.
func reference(b *okf.Bundle, fromID string, s okf.Source) sourceJSON {
	sj := sourceJSON{ID: s.ID, Title: s.Title, Resource: s.Resource}
	if sj.Title == "" {
		sj.Title = s.ID
	}
	if sj.Title == "" {
		sj.Title = s.Resource
	}
	switch {
	case s.Resource == "":
	case okf.IsExternal(s.Resource):
		if !html.IsDangerousURL(s.Resource) {
			sj.Href = s.Resource
		}
	default:
		if h, ok := link(b, fromID, okf.Ref{Target: s.Resource, Field: true}); ok {
			sj.Href = h
		} else {
			sj.Broken = true
		}
	}
	return sj
}

// cite replaces citations in the text under doc with citeNodes.
func cite(doc ast.Node, src []byte, srcs []sourceJSON) {
	byID := map[string]sourceJSON{}
	for _, s := range srcs {
		if s.ID != "" {
			byID[s.ID] = s
		}
	}
	var parents []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.(type) {
		case *ast.Link, *ast.CodeSpan:
			return ast.WalkSkipChildren, nil
		}
		if hasText(n) {
			parents = append(parents, n)
		}
		return ast.WalkContinue, nil
	})
	for _, p := range parents {
		citeRuns(p, src, byID)
	}
}

func hasText(n ast.Node) bool {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if _, ok := c.(*ast.Text); ok {
			return true
		}
	}
	return false
}

// citeRuns handles each run of adjacent text in p, since the parser may
// split one stretch of text into several nodes.
func citeRuns(p ast.Node, src []byte, byID map[string]sourceJSON) {
	for c := p.FirstChild(); c != nil; {
		first, ok := c.(*ast.Text)
		if !ok || first.Value.IsOwned() {
			c = c.NextSibling()
			continue
		}
		last := first
		for {
			next, ok := last.NextSibling().(*ast.Text)
			if !ok || last.SoftLineBreak() || last.HardLineBreak() || next.Value.IsOwned() || next.Value.Index().Start != last.Value.Index().Stop {
				break
			}
			last = next
		}
		c = last.NextSibling()
		citeRun(p, first, last, src, byID)
	}
}

func citeRun(p ast.Node, first, last *ast.Text, src []byte, byID map[string]sourceJSON) {
	start, stop := first.Value.Index().Start, last.Value.Index().Stop
	ms := citeRe.FindAllSubmatchIndex(src[start:stop], -1)
	if ms == nil {
		return
	}
	var nodes []ast.Node
	at := start
	for _, m := range ms {
		if at < start+m[0] {
			nodes = append(nodes, ast.NewText(text.NewSingleLineValueFromIndex(text.NewIndex(at, start+m[0]), textDecoder)))
		}
		n := newCiteNode()
		for id := range strings.SplitSeq(string(src[start+m[2]:start+m[3]]), ",") {
			id = strings.TrimSpace(id)
			s, ok := byID[id]
			if !ok {
				s = sourceJSON{ID: id, Broken: true}
			}
			n.Sources = append(n.Sources, s)
		}
		nodes = append(nodes, n)
		at = start + m[1]
	}
	tail := ast.NewText(text.NewSingleLineValueFromIndex(text.NewIndex(at, stop), textDecoder))
	tail.SetSoftLineBreak(last.SoftLineBreak())
	tail.SetHardLineBreak(last.HardLineBreak())
	nodes = append(nodes, tail)
	after := last.NextSibling()
	for c := ast.Node(first); c != after; {
		next := c.NextSibling()
		p.RemoveChild(c)
		c = next
	}
	for _, n := range nodes {
		if after == nil {
			p.AppendChild(n)
		} else {
			p.InsertBefore(after, n)
		}
	}
}

var citeRenderer = renderer.NodeRendererFunc(func(w io.Writer, _ []byte, n ast.Node, entering bool, _ renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	_, _ = io.WriteString(w, "（source: ")
	for i, s := range n.(*citeNode).Sources {
		if i > 0 {
			_, _ = io.WriteString(w, ", ")
		}
		id := util.EscapeHTML([]byte(s.ID))
		switch {
		case s.Broken && s.Title == "":
			_, _ = io.WriteString(w, `<a class="broken" title="Not in sources: `+string(id)+`">`)
		case s.Broken:
			_, _ = io.WriteString(w, `<a class="broken" title="Not in the bundle: `+string(util.EscapeHTML([]byte(s.Resource)))+`">`)
		case s.Href != "":
			_, _ = io.WriteString(w, `<a href="`+string(util.URLEscape([]byte(s.Href)))+`" title="`+string(util.EscapeHTML([]byte(s.Title)))+`">`)
		default:
			_, _ = io.WriteString(w, `<a title="`+string(util.EscapeHTML([]byte(s.Title)))+`">`)
		}
		_, _ = w.Write(id)
		_, _ = io.WriteString(w, "</a>")
	}
	_, _ = io.WriteString(w, "）")
	return ast.WalkContinue, nil
})
