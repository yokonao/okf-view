package okf

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

var now = time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)

func loadOne(t *testing.T, dir string) *Bundle {
	t.Helper()
	bundles, err := Load(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundles) != 1 {
		t.Fatalf("got %d bundles, want 1", len(bundles))
	}
	return bundles[0]
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "b"), map[string]string{
		"index.md": "---\nokf_version: \"0.2\"\n---\n# B\n",
		"log.md":   "# Log\n",
		"a.md": `---
type: Decision
title: A
tags: [x]
verified: { by: "human:nao", at: 2026-10-01T00:00:00+09:00 }
stale_after: 2026-11-01
---
See [C](/sub/c.md) and [D](sub/d.md) and [x](https://example.com).
`,
		"sub/c.md":   "---\ntype: Reference\nverified: [{ by: ci, at: 2026-10-01 }, { by: human:nao }]\n---\nBack to [A](../a.md).\n",
		"sub/d.md":   "---\ntitle: no type\n---\n",
		"sub/e.md":   "no frontmatter",
		"sub/f.md":   "---\ntype: [\n---\n",
		".hidden.md": "---\ntype: X\n---\n",
	})
	b := loadOne(t, dir)
	if b.Name != "b" || b.OKFVersion != "0.2" {
		t.Errorf("name, version = %q, %q", b.Name, b.OKFVersion)
	}
	ids := make([]string, 0, len(b.Concepts))
	for id := range b.Concepts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	if want := []string{"a", "sub/c"}; !slices.Equal(ids, want) {
		t.Errorf("concepts = %v, want %v", ids, want)
	}
	if b.Logs[""] == nil || b.Indexes[""] == nil {
		t.Error("root log.md or index.md not taken")
	}

	a := b.Concepts["a"]
	if a.Trust != HumanReviewed || !a.Stale || a.Status != "stable" || a.Verified[0].At != "2026-10-01T00:00:00+09:00" {
		t.Errorf("a = %+v", a)
	}
	if c := b.Concepts["sub/c"]; c.Trust != MachineConfirmed || c.Title != "c" || c.Stale {
		t.Errorf("sub/c = %+v", c)
	}
	if !b.Files["sub/d.md"] || !b.Files["sub/e.md"] {
		t.Error("files that aren't concepts not taken")
	}
	if len(b.Skipped) != 1 || b.Skipped[0].Rel != "sub/f.md" || !strings.Contains(b.Skipped[0].Reason, "not valid YAML") {
		t.Errorf("skipped = %v", b.Skipped)
	}
	if got := b.Backlinks["sub/c"]; !slices.Equal(got, []string{"a"}) {
		t.Errorf("backlinks of sub/c = %v", got)
	}
	if got := b.Backlinks["a"]; !slices.Equal(got, []string{"sub/c"}) {
		t.Errorf("backlinks of a = %v", got)
	}
}

func concept(t *testing.T, frontmatter string) *Concept {
	t.Helper()
	c, err := parseConcept("a", &Doc{Body: "---\ntype: X\n" + frontmatter + "\n---\n"}, now)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestProblem(t *testing.T) {
	for _, tt := range []struct {
		frontmatter string
		stale       bool
		problem     string
	}{
		{"stale_after: 2026-11-02", true, ""},
		{"stale_after: 2026-11-02T09:00:01+09:00", false, ""},
		{"stale_after:", false, ""},
		{"stale_after: 2026-11-01T00:00:00", false, "malformed stale_after"},
		{"stale_after: 2026", false, "malformed stale_after"},
		{"status: draft", false, ""},
		{"status: archived", false, `unknown status "archived"`},
	} {
		c := concept(t, tt.frontmatter)
		if c.Stale != tt.stale || (c.Problem == "") != (tt.problem == "") || !strings.Contains(c.Problem, tt.problem) {
			t.Errorf("%s: stale = %v, problem = %q", tt.frontmatter, c.Stale, c.Problem)
		}
	}
}

func TestRefs(t *testing.T) {
	c := concept(t, "sources: { resource: s.md }\nresource: r.md\nexecutor: { resource: e.md }")
	want := []Ref{{"s.md", true}, {"r.md", true}, {"e.md", true}}
	if !slices.Equal(c.Refs, want) || len(c.Sources) != 1 {
		t.Errorf("refs = %v, sources = %v", c.Refs, c.Sources)
	}
}

func TestTrust(t *testing.T) {
	const human, ci = `{ by: "human:nao", at: 2026-10-01T09:00:00+09:00 }`, `{ by: ci, at: 2026-10-02 }`
	for _, tt := range []struct {
		name, frontmatter string
		want              Trust
	}{
		{"no verified", "", Unverified},
		{"no generated", "verified: " + human, HumanReviewed},
		{"empty generated", "generated:\nverified: " + human, HumanReviewed},
		{"verified at the same instant", "generated: { by: x/1, at: 2026-10-01T00:00:00Z }\nverified: " + human, HumanReviewed},
		{"rewritten after the review", "generated: { by: x/1, at: 2026-10-01T00:00:01Z }\nverified: " + human, Unverified},
		{"rewritten, then checked by a process", "generated: { by: x/1, at: 2026-10-01T00:00:01Z }\nverified: [" + human + ", " + ci + "]", MachineConfirmed},
		{"generated without at", "generated: { by: x/1 }\nverified: " + human, Unverified},
		{"generated.at without an offset", "generated: { by: x/1, at: 2026-09-01T00:00:00 }\nverified: " + human, Unverified},
		{"event without at", `verified: { by: "human:nao" }`, Unverified},
	} {
		c := concept(t, tt.frontmatter)
		if c.Trust != tt.want {
			t.Errorf("%s: trust = %q, want %q", tt.name, c.Trust, tt.want)
		}
	}
}

func TestLoadBundlesDir(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"x/a.md": "", "y/b.md": "", "file.md": ""})
	bundles, err := Load(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundles) != 2 || bundles[0].Name != "x" || bundles[1].Name != "y" {
		t.Errorf("bundles = %v", bundles)
	}
	if bundles, err := Load(filepath.Join(dir, "missing"), now); err != nil || bundles != nil {
		t.Errorf("missing dir: %v, %v", bundles, err)
	}
}

func TestLoadLinkOutsideBundle(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, map[string]string{"secret.md": "---\ntype: X\n---\n"})
	write(t, filepath.Join(dir, "b"), map[string]string{"index.md": "", "in/a.md": ""})
	if err := os.Symlink(outside, filepath.Join(dir, "b", "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("in", filepath.Join(dir, "b", "again")); err != nil {
		t.Fatal(err)
	}
	b := loadOne(t, filepath.Join(dir, "b"))
	if b.Concepts["out/secret"] != nil || b.Files["out/secret.md"] {
		t.Error("followed a link out of the bundle")
	}
	if len(b.Skipped) != 2 {
		t.Errorf("skipped = %v", b.Skipped)
	}
}

func TestResolve(t *testing.T) {
	b := &Bundle{
		Files: map[string]bool{"a.md": true, "x/b.md": true, "x/y/c.md": true},
		Dirs:  map[string]bool{"": true, "x": true, "x/y": true},
	}
	for _, tt := range []struct {
		from, target, want string
		ok                 bool
	}{
		{"x/b", "/a.md", "a.md", true},
		{"x/b", "y/c.md#h", "x/y/c.md", true},
		{"x/b", "../a.md", "a.md", true},
		{"x/b", "x/y/c.md", "x/x/y/c.md", false}, // written from the bundle root
		{"x/b", "/x/y/", "x/y", true},
		{"x/b", "missing.md", "x/missing.md", false},
		{"a", "../../etc/passwd", "", false},
		{"a", "https://example.com", "", false},
		{"a", "#h", "", false},
		{"a", "x/%62.md", "x/b.md", true},
	} {
		got, ok := b.Resolve(tt.from, tt.target)
		if got != tt.want || ok != tt.ok {
			t.Errorf("Resolve(%q, %q) = %q, %v; want %q, %v", tt.from, tt.target, got, ok, tt.want, tt.ok)
		}
	}
}

func TestResolveRef(t *testing.T) {
	for _, tt := range []struct {
		version string
		field   bool
		want    string
	}{
		{"", true, "x/y/c.md"},
		{"0.2", true, "x/y/c.md"},
		{"0.2", false, "x/x/y/c.md"},
		{"0.3", true, "x/x/y/c.md"},
	} {
		b := &Bundle{OKFVersion: tt.version, Files: map[string]bool{"x/b.md": true, "x/y/c.md": true}}
		got, ok := b.ResolveRef("x/b", Ref{Target: "x/y/c.md", Field: tt.field})
		if got != tt.want || ok != (tt.want == "x/y/c.md") {
			t.Errorf("%q, field %v: %q, %v", tt.version, tt.field, got, ok)
		}
	}
}

func TestDir(t *testing.T) {
	home, _ := os.UserHomeDir()
	t.Setenv("OKF_DIR", "~/.okf")
	if got, _ := Dir(""); got != filepath.Join(home, ".okf") {
		t.Errorf("Dir from OKF_DIR = %q", got)
	}
	if got, _ := Dir("/b"); got != "/b" {
		t.Errorf("Dir(/b) = %q", got)
	}
	t.Setenv("OKF_DIR", "")
	if _, err := Dir(""); err == nil {
		t.Error("Dir without OKF_DIR succeeded")
	}
}
