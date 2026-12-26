// Package web serves a browser UI over OKF bundles.
package web

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/text"

	"github.com/yokonao/okf-view/internal/okf"
)

//go:embed index.html
var indexHTML []byte

type Server struct {
	Dir string
	Now func() time.Time
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Bundle content is rendered without raw HTML, but keep scripts to the page's own.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/data", s.data)
	mux.HandleFunc("GET /files/{bundle}/{path...}", s.file)
	return mux
}

func (s *Server) load() ([]*okf.Bundle, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	return okf.Load(s.Dir, now())
}

type skipJSON struct {
	Rel    string `json:"rel"`
	Reason string `json:"reason"`
}

type bundleJSON struct {
	Name       string     `json:"name"`
	Root       string     `json:"root"`
	OKFVersion string     `json:"okfVersion,omitempty"`
	Skipped    []skipJSON `json:"skipped"`
}

// pageJSON is a concept, a directory (with its index.md, if any) or a log.md.
// Key is "<bundle>/<path>", with a trailing "/" for a directory.
type pageJSON struct {
	Key         string   `json:"key"`
	Kind        string   `json:"kind"`
	Bundle      string   `json:"bundle"`
	Rel         string   `json:"rel"`
	Dir         string   `json:"dir"`
	File        string   `json:"file,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Status      string   `json:"status,omitempty"`
	// SupersededBy is the replacement of a deprecated concept.
	SupersededBy *sourceJSON  `json:"supersededBy,omitempty"`
	StaleAfter   string       `json:"staleAfter,omitempty"`
	Stale        bool         `json:"stale,omitempty"`
	Trust        okf.Trust    `json:"trust,omitempty"`
	Verified     []okf.Stamp  `json:"verified,omitempty"`
	Generated    *okf.Stamp   `json:"generated,omitempty"`
	Modified     *time.Time   `json:"modified,omitempty"`
	Problem      string       `json:"problem,omitempty"`
	Sources      []sourceJSON `json:"sources,omitempty"`
	Body         string       `json:"body,omitempty"`
	HTML         string       `json:"html"`
	Backlinks    []string     `json:"backlinks,omitempty"`
	Log          string       `json:"log,omitempty"`
	// Files are the paths of the files directly in a directory that aren't concepts, an index.md or a log.md.
	Files []string `json:"files,omitempty"`
}

type dataJSON struct {
	Dir     string       `json:"dir"`
	Bundles []bundleJSON `json:"bundles"`
	Pages   []pageJSON   `json:"pages"`
}

func (s *Server) data(w http.ResponseWriter, _ *http.Request) {
	bundles, err := s.load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := dataJSON{Dir: s.Dir, Bundles: []bundleJSON{}, Pages: []pageJSON{}}
	for _, b := range bundles {
		bj := bundleJSON{Name: b.Name, Root: b.Root, OKFVersion: b.OKFVersion, Skipped: []skipJSON{}}
		for _, sk := range b.Skipped {
			bj.Skipped = append(bj.Skipped, skipJSON(sk))
		}
		out.Bundles = append(out.Bundles, bj)
		out.Pages = append(out.Pages, pages(b)...)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func pages(b *okf.Bundle) []pageJSON {
	var out []pageJSON
	dirs := make([]string, 0, len(b.Dirs))
	for d := range b.Dirs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	files := map[string][]string{}
	for f := range b.Files {
		if isPage(b, f) {
			continue
		}
		d := path.Dir(f)
		if d == "." {
			d = ""
		}
		files[d] = append(files[d], f)
	}
	for _, d := range dirs {
		p := pageJSON{Key: dirKey(b.Name, d), Kind: "dir", Bundle: b.Name, Rel: d, Dir: path.Dir(d), Title: path.Base(d)}
		if d == "" {
			p.Dir, p.Title, p.Description = "", b.Name, b.Description
			if b.Title != "" {
				p.Title = b.Title
			}
		} else if p.Dir == "." {
			p.Dir = ""
		}
		p.Files = files[d]
		sort.Strings(p.Files)
		if idx := b.Indexes[d]; idx != nil {
			_, body, _ := okf.Frontmatter(idx.Body)
			p.File, p.Body, p.Modified = idx.Path, body, &idx.Modified
			p.HTML = render(b, path.Join(d, "index"), body, nil)
		}
		if lg := b.Logs[d]; lg != nil {
			rel := path.Join(d, "log.md")
			p.Log = b.Name + "/" + rel
			out = append(out, pageJSON{
				Key: p.Log, Kind: "log", Bundle: b.Name, Rel: rel, Dir: d, File: lg.Path,
				Title: "log.md", Body: lg.Body, Modified: &lg.Modified,
				HTML: render(b, path.Join(d, "log"), lg.Body, nil),
			})
		}
		out = append(out, p)
	}
	for _, c := range b.Concepts {
		dir := path.Dir(c.ID)
		if dir == "." {
			dir = ""
		}
		srcs := sources(b, c)
		p := pageJSON{
			Key: b.Name + "/" + c.ID + ".md", Kind: "concept", Bundle: b.Name, Rel: c.ID, Dir: dir, File: c.Path,
			Title: c.Title, Description: c.Description, Type: c.Type, Tags: c.Tags,
			Status: c.Status, StaleAfter: c.StaleAfter, Stale: c.Stale, Trust: c.Trust,
			Verified: c.Verified, Generated: c.Generated, Modified: &c.Modified, Problem: c.Problem,
			Sources: srcs, Body: c.Body, HTML: render(b, c.ID, c.Body, srcs),
		}
		if c.SupersededBy != "" {
			r := reference(b, c.ID, okf.Source{Resource: c.SupersededBy})
			if rel, ok := b.ResolveRef(c.ID, okf.Ref{Target: c.SupersededBy, Field: true}); ok {
				if to := b.Concepts[strings.TrimSuffix(rel, ".md")]; to != nil {
					r.Title = to.Title
				}
			}
			p.SupersededBy = &r
		}
		for _, from := range b.Backlinks[c.ID] {
			p.Backlinks = append(p.Backlinks, b.Name+"/"+from+".md")
		}
		for _, from := range b.SiblingBacklinks[c.ID] {
			p.Backlinks = append(p.Backlinks, from.Bundle+"/"+from.ID+".md")
		}
		out = append(out, p)
	}
	return out
}

func dirKey(bundle, dir string) string {
	if dir == "" {
		return bundle + "/"
	}
	return bundle + "/" + dir + "/"
}

var (
	mdParser   = parser.New(parser.WithExtensions(extension.NewGFMParser()))
	mdRenderer = html.New(html.WithExtensions(extension.NewGFMHTMLRenderer()), html.WithNodeRenderer(kindCite, citeRenderer))
	// textDecoder is the decoder parser.New uses by default, for Text nodes that cite splits off.
	textDecoder = text.NewDecoder()
)

// render converts Markdown to HTML with links within the bundle pointing at
// the UI's pages and citations of srcs linked to them. fromID is the
// document's path without ".md". Raw HTML in the source is escaped.
func render(b *okf.Bundle, fromID, body string, srcs []sourceJSON) string {
	src := []byte(body)
	doc := mdParser.Parse(src)
	if srcs != nil {
		cite(doc, src, srcs)
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			rewrite(b, fromID, n, src, &n.Destination)
		case *ast.Image:
			rewrite(b, fromID, n, src, &n.Destination)
		}
		return ast.WalkContinue, nil
	})
	var buf bytes.Buffer
	if err := mdRenderer.Render(&buf, src, doc); err != nil {
		return "<pre>" + err.Error() + "</pre>"
	}
	return buf.String()
}

func rewrite(b *okf.Bundle, fromID string, n ast.Node, src []byte, dest *text.SingleLineValue) {
	raw := dest.Value(src)
	if okf.IsExternal(raw) {
		return
	}
	h, ok := link(b, fromID, okf.Ref{Target: raw})
	if !ok {
		n.SetAttribute("class", text.NewMultiLineValueFromString("broken", text.IdentityDecoder))
		n.SetAttribute("title", text.NewMultiLineValueFromString("Not in the bundle: "+raw, text.IdentityDecoder))
		return
	}
	*dest = text.NewSingleLineValueFromString(h, text.IdentityDecoder)
}

// isPage reports whether the UI has a page for the file at rel.
func isPage(b *okf.Bundle, rel string) bool {
	id, isMD := strings.CutSuffix(rel, ".md")
	name := path.Base(rel)
	return isMD && (b.Concepts[id] != nil || name == "index.md" || name == "log.md")
}

// link is where the UI shows ref, as written in the document fromID, if it exists.
func link(b *okf.Bundle, fromID string, ref okf.Ref) (string, bool) {
	if rel, ok := b.ResolveRef(fromID, ref); ok {
		return href(b, rel), true
	}
	if o, rel, ok := b.ResolveSibling(fromID, ref.Target); ok {
		return href(o, rel), true
	}
	return "", false
}

// href is where the UI shows the file or directory at rel.
func href(b *okf.Bundle, rel string) string {
	switch {
	case b.Dirs[rel]:
		return "#" + dirKey(b.Name, rel)
	case path.Base(rel) == "index.md":
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		return "#" + dirKey(b.Name, dir)
	case isPage(b, rel):
		return "#" + b.Name + "/" + rel
	}
	return "files/" + b.Name + "/" + rel
}

// file serves a file in a bundle, such as an image a concept embeds.
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	bundles, err := s.load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	name, rel := r.PathValue("bundle"), r.PathValue("path")
	for _, b := range bundles {
		// Only files the scan took in, so links leading out of the bundle are not followed.
		if b.Name != name || !b.Files[rel] {
			continue
		}
		f, err := os.Open(b.Root + "/" + rel)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Security-Policy", "sandbox")
		if strings.HasSuffix(rel, ".md") {
			// Browsers download text/markdown instead of showing it.
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		http.ServeContent(w, r, path.Base(rel), info.ModTime(), f)
		return
	}
	http.NotFound(w, r)
}
