# Changelog

## v0.0.7 - 2026-12-27

### Changed

- The trust tier counts only `verified` events at or after `generated.at`, as OKF v0.3 §5.3 requires, so a concept rewritten after its review is no longer shown as human reviewed. The side sheet marks the earlier events as outdated. Events without `by` or `at` are ignored.
- A `.md` file without a `type` isn't a concept (OKF v0.3 §3.2). It's listed among the directory's files. One whose frontmatter isn't valid is listed as skipped.
- A `stale_after` that doesn't parse, such as a date-time without an offset, and an unknown `status` are shown as problems.
- Links resolve from the file that contains them. Only path fields such as `sources[].resource` fall back to the bundle root, and only in bundles up to v0.2 or of no version (OKF v0.3 §12.1).

### Added

- A deprecated concept links to its replacement, `superseded_by` (OKF v0.3 §5.4).
- A bundle shows the `title` and `description` of its root `index.md` (OKF v0.3 §8.1).
- The path fields `resource`, `computation`, `executor.resource` and `attester.resource` count as links between concepts (OKF v0.3 §6.4).
- A single `sources` entry without the list dash is read as a list of one.

## v0.0.6 - 2026-12-20

### Security

- Built with Go 1.27.5, which includes security fixes to the `encoding/json`, `encoding/json/v2`, `mime`, `mime/multipart`, and `net/http` packages.

### Changed

- Concept bodies are rendered with goldmark v2.2.0 instead of v1, and frontmatter is parsed with go.yaml.in/yaml v4 instead of v3.

## v0.0.5 - 2026-11-29

### Security

- Built with Go 1.27.4, which includes security fixes to cgo, the `go` command, the compiler, the linker, and the `net/http` package.

## v0.0.4 - 2026-11-11

### Fixed

- Autolinks in concept bodies leave out punctuation exposed by an unmatched `)`, so `(https://example.com/path.)` links `https://example.com/path` (goldmark v1.8.7).
- A blank line containing a tab inside an indented code block no longer gains stray indentation (goldmark v1.8.7).

## v0.0.3 - 2026-11-04

### Added

- The trust filter has "Not human reviewed", which selects machine confirmed and unverified concepts together, and the header counts concepts not human reviewed.
- A directory's side sheet lists the files in it that aren't concepts, each opening in a new tab, and a box on the map counts them next to its concepts.
- Links into sibling bundles: a relative link leaving its bundle by one level, such as `../kakeibo/accounts/index.md`, opens in the bundle it names when `serve` loaded it from the same directory, and is drawn on the map and counted as a backlink. This is an extension OKF v0.2 doesn't define.

## v0.0.2 - 2026-11-04

### Added

- The side sheet lists a concept's `sources`, each linked to its resource, and links `（source: <id>）` citations in the body to their sources. Ids missing from `sources` and resources missing from the bundle are marked like broken links.
- The side sheet can be maximized to the whole window and restored, with a button in its header or M. The state holds while moving between pages.

### Changed

- Directories, bundles included, are titled by their names instead of their `index.md`'s leading heading, which OKF uses to group entries.

## v0.0.1 - 2026-11-02

### Added

- `serve` browses OKF bundles: a map of every bundle with directories as nested boxes and links between concepts as arrows, search and filters by bundle, type, trust tier and state, and concept, directory and log pages.
