package okf

import (
	"path"
	"slices"
	"sort"
	"strings"
)

// Links into sibling bundles are an okf-view extension and a deliberate
// deviation from OKF v0.3, which calls a value resolving outside the bundle
// root external and has consumers not read it from the local file system (§6),
// but defines no other way to link across bundles. A relative link leaving
// the bundle by one level, `../<name>/<rest>`, resolves into the bundle
// <name>, and only when that was loaded from the same directory in its own
// right. Drop this file, SiblingBacklinks and their callers once OKF defines
// links across bundles.

// SiblingRef names a concept in a bundle.
type SiblingRef struct {
	Bundle string
	ID     string
}

// ResolveSibling returns the sibling bundle and the path within it that
// target, as written in the document fromID, points to, and whether it does.
func (b *Bundle) ResolveSibling(fromID, target string) (*Bundle, string, bool) {
	clean := cleanTarget(target)
	if clean == "" || strings.HasPrefix(clean, "/") {
		return nil, "", false
	}
	rest, ok := strings.CutPrefix(path.Join(path.Dir(fromID), clean), "../")
	if !ok {
		return nil, "", false
	}
	name, rel, _ := strings.Cut(rest, "/")
	for _, o := range b.siblings {
		if o != b && o.Name == name && (o.Files[rel] || o.Dirs[rel]) {
			return o, rel, true
		}
	}
	return nil, "", false
}

func linkSiblings(bs []*Bundle) {
	for _, b := range bs {
		b.siblings = bs
	}
	for _, b := range bs {
		for _, c := range b.Concepts {
			for _, ref := range c.Refs {
				o, rel, ok := b.ResolveSibling(c.ID, ref.Target)
				id, isMD := strings.CutSuffix(rel, ".md")
				if !ok || !isMD || o.Concepts[id] == nil {
					continue
				}
				if o.SiblingBacklinks == nil {
					o.SiblingBacklinks = map[string][]SiblingRef{}
				}
				o.SiblingBacklinks[id] = append(o.SiblingBacklinks[id], SiblingRef{Bundle: b.Name, ID: c.ID})
			}
		}
	}
	for _, b := range bs {
		for id, from := range b.SiblingBacklinks {
			sort.Slice(from, func(i, j int) bool {
				return from[i].Bundle+"/"+from[i].ID < from[j].Bundle+"/"+from[j].ID
			})
			b.SiblingBacklinks[id] = slices.Compact(from)
		}
	}
}
