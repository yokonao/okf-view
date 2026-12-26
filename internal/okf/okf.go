// Package okf reads Open Knowledge Format bundles the way cc-okf does.
package okf

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Dir returns the bundles directory: dir when set, otherwise $OKF_DIR.
// A leading ~ means the home directory.
func Dir(dir string) (string, error) {
	if dir == "" {
		dir = os.Getenv("OKF_DIR")
	}
	if dir == "" {
		return "", errors.New("no bundles directory: pass one or set OKF_DIR")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return expandHome(dir, home), nil
}

func expandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return p
}

type Trust string

const (
	Unverified       Trust = "unverified"
	MachineConfirmed Trust = "machine-confirmed"
	HumanReviewed    Trust = "human-reviewed"
)

type Stamp struct {
	By string `json:"by"`
	At string `json:"at,omitempty"`
	// Outdated marks a verification that doesn't count toward the trust tier,
	// as the content may have changed after it (OKF §5.3).
	Outdated bool `json:"outdated,omitempty"`
}

// Source is an entry of a concept's `sources`.
type Source struct {
	ID       string
	Resource string
	Title    string
}

type Concept struct {
	// ID is the path within the bundle without ".md" (OKF §2).
	ID          string
	Path        string
	Modified    time.Time
	Type        string
	Title       string
	Description string
	Tags        []string
	// Status is "stable" when absent (OKF §5.4).
	Status string
	// SupersededBy is the path to the replacement of a deprecated concept, as written (OKF §5.4).
	SupersededBy string
	StaleAfter   string
	Stale        bool
	Verified     []Stamp
	Trust        Trust
	Generated    *Stamp
	Sources      []Source
	Body         string
	// Refs are link targets in the body and path field values, as written.
	Refs []Ref
	// Problem is what in the frontmatter doesn't follow OKF, or "".
	Problem string
}

// Ref is a link target or, when Field, the value of a path field (OKF §6.2).
type Ref struct {
	Target string
	Field  bool
}

// Doc is an index.md or log.md.
type Doc struct {
	Path     string
	Modified time.Time
	Body     string
}

type Bundle struct {
	Name       string
	Root       string
	OKFVersion string
	// Title and Description are from the root index.md (OKF §8.1).
	Title       string
	Description string
	// Concepts are the .md files with a `type`, reserved names aside (OKF §3.2).
	Concepts map[string]*Concept
	// Files and Dirs are paths within the bundle; "" is the root directory.
	Files   map[string]bool
	Dirs    map[string]bool
	Indexes map[string]*Doc
	Logs    map[string]*Doc
	// Backlinks maps a concept ID to the IDs of the concepts linking to it.
	Backlinks map[string][]string
	// SiblingBacklinks are backlinks from other bundles; see sibling.go.
	SiblingBacklinks map[string][]SiblingRef
	siblings         []*Bundle
	Skipped          []Skip
}

type Skip struct {
	Rel    string
	Reason string
}

// Load scans every bundle: the directories, or links to directories,
// directly under dir. A dir with its own index.md is a bundle itself.
// A missing dir holds no bundles.
func Load(dir string, now time.Time) ([]*Bundle, error) {
	if _, err := os.Stat(filepath.Join(dir, "index.md")); err == nil {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		b, err := scan(filepath.Base(abs), dir, now)
		if err != nil {
			return nil, err
		}
		return []*Bundle{b}, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var bundles []*Bundle
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		root := filepath.Join(dir, e.Name())
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			continue
		}
		b, err := scan(e.Name(), root, now)
		if err != nil {
			return nil, err
		}
		bundles = append(bundles, b)
	}
	linkSiblings(bundles)
	return bundles, nil
}

func scan(name, root string, now time.Time) (*Bundle, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	b := &Bundle{
		Name:      name,
		Root:      root,
		Concepts:  map[string]*Concept{},
		Files:     map[string]bool{},
		Dirs:      map[string]bool{"": true},
		Indexes:   map[string]*Doc{},
		Logs:      map[string]*Doc{},
		Backlinks: map[string][]string{},
	}
	// Real paths already walked, so a link back into the tree is not walked again.
	walked := map[string]bool{realRoot: true}
	var walk func(dirRel string) error
	walk = func(dirRel string) error {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dirRel)))
		if err != nil {
			return err
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
				continue
			}
			rel := path.Join(dirRel, e.Name())
			if err := b.take(e, dirRel, rel, realRoot, walked, walk, now); err != nil {
				b.Skipped = append(b.Skipped, Skip{Rel: rel, Reason: err.Error()})
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	if idx := b.Indexes[""]; idx != nil {
		data, _, _ := Frontmatter(idx.Body)
		if v := data["okf_version"]; v != nil && v != "" {
			b.OKFVersion = fmt.Sprint(v)
		}
		title, _ := data["title"].(string)
		description, _ := data["description"].(string)
		b.Title, b.Description = strings.TrimSpace(title), strings.TrimSpace(description)
	}
	b.linkBack()
	return b, nil
}

func (b *Bundle) take(e fs.DirEntry, dirRel, rel, realRoot string, walked map[string]bool, walk func(string) error, now time.Time) error {
	p := filepath.Join(b.Root, filepath.FromSlash(rel))
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if info.IsDir() {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			return err
		}
		if r, err := filepath.Rel(realRoot, target); err != nil || r == ".." || strings.HasPrefix(r, "../") {
			return fmt.Errorf("links to %s, outside the bundle", target)
		}
		if walked[target] {
			return fmt.Errorf("%s is already walked through another path", target)
		}
		walked[target] = true
		b.Dirs[rel] = true
		return walk(rel)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	b.Files[rel] = true
	if !strings.HasSuffix(rel, ".md") {
		return nil
	}
	src, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	doc := &Doc{Path: p, Modified: info.ModTime(), Body: string(src)}
	switch e.Name() {
	case "index.md":
		b.Indexes[dirRel] = doc
	case "log.md":
		b.Logs[dirRel] = doc
	default:
		c, err := parseConcept(strings.TrimSuffix(rel, ".md"), doc, now)
		if err != nil {
			return err
		}
		if c != nil {
			b.Concepts[c.ID] = c
		}
	}
	return nil
}

func (b *Bundle) linkBack() {
	for _, c := range b.Concepts {
		for _, ref := range c.Refs {
			rel, ok := b.ResolveRef(c.ID, ref)
			if !ok || !strings.HasSuffix(rel, ".md") {
				continue
			}
			target := strings.TrimSuffix(rel, ".md")
			if target == c.ID || b.Concepts[target] == nil {
				continue
			}
			b.Backlinks[target] = append(b.Backlinks[target], c.ID)
		}
	}
	for id, from := range b.Backlinks {
		sort.Strings(from)
		b.Backlinks[id] = slices.Compact(from)
	}
}

var externalRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)

// IsExternal reports whether target points outside the bundle.
func IsExternal(target string) bool {
	return externalRe.MatchString(target) || strings.HasPrefix(target, "//") || strings.HasPrefix(target, "#")
}

// Resolve returns the path within the bundle that the link target, as written
// in the document at fromID (a path without ".md"), points to, and whether it
// exists. A target starting with "/" is relative to the bundle root, any other
// to the document's directory (OKF §6).
func (b *Bundle) Resolve(fromID, target string) (string, bool) {
	clean := cleanTarget(target)
	if clean == "" {
		return "", false
	}
	exists := func(rel string) bool { return b.Files[rel] || b.Dirs[rel] }
	if strings.HasPrefix(clean, "/") {
		rel := strings.TrimPrefix(path.Clean(clean), "/")
		return rel, exists(rel)
	}
	fromDir := path.Join(path.Dir(fromID), clean)
	if exists(fromDir) {
		return fromDir, true
	}
	if strings.HasPrefix(fromDir, "..") {
		return "", false
	}
	return fromDir, false
}

// ResolveRef is Resolve for a link or a path field. The v0.2 examples wrote
// path fields from the bundle root, so in a bundle up to v0.2 or of no
// version, one that doesn't resolve is tried from there (OKF §12.1).
func (b *Bundle) ResolveRef(fromID string, ref Ref) (string, bool) {
	rel, ok := b.Resolve(fromID, ref.Target)
	if ok || !ref.Field || strings.HasPrefix(ref.Target, "/") || !upToV02(b.OKFVersion) {
		return rel, ok
	}
	if fromRoot, ok := b.Resolve("", ref.Target); ok {
		return fromRoot, true
	}
	return rel, false
}

func upToV02(version string) bool {
	return version == "" || version == "0.1" || version == "0.2"
}

// cleanTarget is target as a path without its fragment and query, or "" when external or malformed.
func cleanTarget(target string) string {
	if IsExternal(target) {
		return ""
	}
	clean, _, _ := strings.Cut(target, "#")
	clean, _, _ = strings.Cut(clean, "?")
	clean, err := url.PathUnescape(clean)
	if err != nil {
		return ""
	}
	return clean
}

// parseConcept returns nil for a file without a `type`, which is not a
// concept (OKF §3.2), and an error for one whose frontmatter is broken.
func parseConcept(id string, doc *Doc, now time.Time) (*Concept, error) {
	data, body, err := Frontmatter(doc.Body)
	if err != nil {
		return nil, err
	}
	str := func(v any) string {
		s, _ := v.(string)
		if strings.TrimSpace(s) == "" {
			return ""
		}
		return s
	}
	// A status or stale_after of another type is wrong rather than absent.
	raw := func(v any) string {
		if v == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}
	if str(data["type"]) == "" {
		return nil, nil
	}
	c := &Concept{
		ID:          id,
		Path:        doc.Path,
		Modified:    doc.Modified,
		Type:        str(data["type"]),
		Title:       str(data["title"]),
		Description: str(data["description"]),
		Tags:        stringList(data["tags"]),
		Status:      raw(data["status"]),
		StaleAfter:  raw(data["stale_after"]),
		Verified:    verifications(data["verified"], data["generated"]),
		Body:        body,
	}
	if c.Title == "" {
		c.Title = path.Base(id)
	}
	if c.Status == "" {
		c.Status = "stable"
	}
	if g := stamps(data["generated"]); len(g) > 0 {
		c.Generated = &g[0]
	}
	c.Trust = Unverified
	for _, v := range c.Verified {
		if v.Outdated {
			continue
		}
		if strings.HasPrefix(v.By, "human:") {
			c.Trust = HumanReviewed
			break
		}
		c.Trust = MachineConfirmed
	}
	var problems []string
	if !slices.Contains([]string{"draft", "stable", "deprecated"}, c.Status) {
		problems = append(problems, fmt.Sprintf("unknown status %q: don't take it as current", c.Status))
	}
	if c.StaleAfter != "" {
		if t, ok := parseTimestamp(c.StaleAfter); ok {
			c.Stale = !now.Before(t)
		} else {
			// Never fresh (OKF §5.5).
			problems = append(problems, fmt.Sprintf("malformed stale_after %q: it may be stale", c.StaleAfter))
		}
	}
	if c.Status == "deprecated" {
		c.SupersededBy = str(data["superseded_by"])
	}
	c.Problem = strings.Join(problems, "; ")
	for _, target := range bodyLinks(body) {
		c.Refs = append(c.Refs, Ref{Target: target})
	}
	field := func(v any) {
		if target := str(v); target != "" {
			c.Refs = append(c.Refs, Ref{Target: target, Field: true})
		}
	}
	for _, s := range toList(data["sources"]) {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		src := Source{ID: str(m["id"]), Resource: str(m["resource"]), Title: str(m["title"])}
		if src.ID == "" && src.Resource == "" {
			continue
		}
		c.Sources = append(c.Sources, src)
		field(src.Resource)
	}
	field(data["resource"])
	field(data["computation"])
	field(data["superseded_by"])
	for _, key := range []string{"executor", "attester"} {
		m, _ := data[key].(map[string]any)
		field(m["resource"])
	}
	return c, nil
}

// toList is v as a list; one item stands for a list of one (OKF §11.2).
func toList(v any) []any {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		return v
	}
	return []any{v}
}

// parseTimestamp reads an RFC 3339 date-time with an offset, or a date
// meaning its start in UTC (OKF §5).
func parseTimestamp(s string) (time.Time, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// verifications reads `verified`, ignoring events without both `by` and `at`
// (OKF §5.2). An event is outdated unless its time is at or after that of
// generated, or generated is absent; times that can't be compared make it
// outdated, so a doubt lowers the tier.
func verifications(verified, generated any) []Stamp {
	var out []Stamp
	m, _ := generated.(map[string]any)
	at, _ := m["at"].(string)
	since, sinceOK := parseTimestamp(at)
	for _, v := range stamps(verified) {
		if v.At == "" {
			continue
		}
		if generated != nil && generated != "" {
			t, ok := parseTimestamp(v.At)
			v.Outdated = !ok || !sinceOK || t.Before(since)
		}
		out = append(out, v)
	}
	return out
}

// stamps reads `verified` or `generated`: a mapping or a list of them (OKF §5.2).
func stamps(v any) []Stamp {
	var out []Stamp
	for _, item := range toList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		by, _ := m["by"].(string)
		if by == "" {
			continue
		}
		at, _ := m["at"].(string)
		out = append(out, Stamp{By: by, At: at})
	}
	return out
}

func stringList(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

var blockRe = regexp.MustCompile(`^---[ \t]*\r?\n(?:([\s\S]*?)\r?\n)?---[ \t]*(?:\r?\n|$)`)

// Frontmatter splits a document into its YAML frontmatter, empty when it has
// none, and its body. Timestamps stay strings, as they are written.
func Frontmatter(text string) (map[string]any, string, error) {
	src := strings.TrimPrefix(text, "\uFEFF")
	m := blockRe.FindStringSubmatchIndex(src)
	if m == nil {
		return map[string]any{}, src, nil
	}
	body := src[m[1]:]
	var node yaml.Node
	if m[2] >= 0 {
		if err := yaml.NewDecoder(strings.NewReader(src[m[2]:m[3]])).Decode(&node); err != nil && !errors.Is(err, io.EOF) {
			msg, _, _ := strings.Cut(err.Error(), "\n")
			return map[string]any{}, body, errors.New("frontmatter is not valid YAML: " + msg)
		}
	}
	if node.Kind == 0 {
		return map[string]any{}, body, nil
	}
	keepTimestamps(&node)
	var data any
	if err := node.Decode(&data); err != nil {
		return map[string]any{}, body, fmt.Errorf("frontmatter is not valid YAML: %w", err)
	}
	switch d := data.(type) {
	case nil:
		return map[string]any{}, body, nil
	case map[string]any:
		return d, body, nil
	}
	return map[string]any{}, body, errors.New("frontmatter is not a mapping")
}

// keepTimestamps makes timestamps decode as the strings they are written as.
func keepTimestamps(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!timestamp" {
		n.Tag = "!!str"
	}
	for _, c := range n.Content {
		keepTimestamps(c)
	}
}

var (
	fenceRe = regexp.MustCompile("(?ms)^(```|~~~).*?^(```|~~~)")
	linkRe  = regexp.MustCompile(`(!?)\[[^\]]*\]\(\s*<?([^)\s>]+)>?(?:\s+["'][^)]*["'])?\s*\)`)
)

func bodyLinks(body string) []string {
	prose := fenceRe.ReplaceAllString(body, "")
	var out []string
	seen := map[string]bool{}
	for _, m := range linkRe.FindAllStringSubmatch(prose, -1) {
		if m[1] == "!" || seen[m[2]] {
			continue
		}
		seen[m[2]] = true
		out = append(out, m[2])
	}
	return out
}
