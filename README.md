# epumb

EPUB 2/3 -> editable Markdown archive (`book.md` + `images/`) -> reproducible EPUB 3.

Single-binary Go CLI with two external dependencies (`golang.org/x/net/html`, `golang.org/x/image/tiff`). Strips messy publisher HTML/CSS while preserving structure, inline formatting, metadata, footnotes, tables, lists, code, images, fonts, and RTL reading direction.

```text
UNPACK:
book.epub ──► 
internal/epub ──► 
internal/unpack ──► 
workdir/
├── book.md
├── images/
├── fonts/       (optional: -fonts)
└── removed.md   (filtered boilerplate)

PACK:
workdir/ (or .zip) ──► 
internal/markdown ──► 
internal/pack ──► 
book.clean.epub (EPUB 3 + NCX)
```

---

## Build & Test

Requires **Go 1.26+**.

```sh
go build -ldflags="-s -w" .
go vet ./...
go test -race -cover ./...

# Fuzz targets
go test -fuzz=^FuzzParseMD$ -fuzztime=15s ./internal/markdown
go test -fuzz=^FuzzOpenBook$ -fuzztime=15s ./internal/epub
go test -fuzz=^FuzzExpandSelfClosingXHTML$ -fuzztime=15s ./internal/epub
go test -fuzz=^FuzzUnpack$ -fuzztime=15s ./internal/unpack
```

If you have [Task](https://taskfile.dev) installed, [Taskfile.yml](Taskfile.yml) provides shortcuts for the same commands plus cross-platform release builds:

```sh
task build                  # local binary
task test                   # go test -race -cover ./...
task fuzz                   # all fuzz targets (override with FUZZTIME=30s)
task release VERSION=0.2.2  # build zipped release binaries in dist/
```

---

## CLI Usage

```sh
epumb unpack [options] book.epub [output_dir]        # default: <stem> (or <name>_md if extensionless)
epumb pack   [options] dir|archive.zip [output.epub] # default: <abs_input>.clean.epub (single-folder .zip ok)
epumb version                                        # defaults to dev (with VCS rev; override with -ldflags="-X main.version=...")
```

Flags may appear before or after positional arguments (`parseArgs` continues parsing past paths).

### `unpack` flags

| Flag | Default | Behavior |
|---|---|---|
| `-map class=action,...` | none | Override CSS class semantics: `break`, `quote`, `epigraph`, `center`, `right`, `plain`, `h1`, `h2`, `h3`, `drop` |
| `-keep-all` | `false` | Keep boilerplate pages (TOC, copyright, title page, author bio) in `book.md` instead of `removed.md` |
| `-no-small-images` | `false` | Skip decorative images with height <= 80 px |
| `-fonts` | `false` | Extract un-obfuscated embedded fonts to `fonts/` |
| `-j` | `false` | Write deterministic JSON summary to stdout (errors still go to stderr) |

### `pack` flags

| Flag | Default | Behavior |
|---|---|---|
| `-jpeg-quality N` | `0` (off) | Lossy JPEG recompression (`1`-`95`; `75`-`85` recommended) |
| `-j` | `false` | Write deterministic JSON summary to stdout (errors still go to stderr) |

Environment:
- `SOURCE_DATE_EPOCH`: Unix timestamp written to `dcterms:modified` for byte-for-byte reproducible EPUB output.

---

## `book.md` Format

| Syntax | Meaning |
|---|---|
| Leading `---` ... `---` | YAML frontmatter: `title`, `subtitle`, `author`, `contributor`, `language`, `direction`, `series`, `series_index`, `publisher`, `date`, `identifier`, `identifiers`, `rights`, `source`, `type`, `format`, `relation`, `coverage`, `tags`, `description`, `cover`, `epumb_version`, `epumb_source_sha256`, plus preserved `schema:*`, `a11y:*`, `dcterms:*`, `calibre:*`, etc. |
| `#` / `##` / `###` | Part (new file) / Chapter (new file) / Subheading (in-page). Inline formatting preserved. |
| Blank line | Paragraph break |
| Trailing `\` | Hard line break (`<br/>`) |
| `_italic_`, `**bold**` / `__bold__` | Italic / bold (`*italic*` emitted intraword so `snake_case` stays intact) |
| `` `code` `` | Inline code (multi-backtick fences supported) |
| `[text](url)` | External link (`http://`, `https://`, `mailto:`) |
| `<u>`, `<sup>`, `<sub>`, `~~strike~~` | Underline, superscript, subscript, strikethrough (`<s>`/`<del>`) |
| `* * *` | Scene break |
| `---` (in body) | Explicit XHTML file split |
| `::: epigraph` ... `:::` | Fenced container (`epigraph`, `quote`, `center`, `right`) |
| `> text` | Quote block (`::: quote`) |
| ```` ``` ```` ... ```` ``` ```` | Fenced code block (`<pre><code>`) |
| `![alt](images/x.jpg)` | Image (standalone block or inline) |
| `text[^1]` and `[^1]: note` | Footnote ref & definition (supports multi-line indented continuation, inline styles, images, code, flattened tables) |
| `<!-- ... -->` | HTML comment (stripped on pack, except inside code spans/blocks) |
| `- item` / `* item` / `+ item` / `1. item` / `1) item` | Unordered (`<ul>`) / ordered (`<ol>`, including `start="N"`) and nested lists |
| `\| a \| b \|` | Table row (`\| --- \|` marks header row; supports escaped `\|` and pipes inside `` `code` ``; `<caption>` extracted as paragraph) |

---

## Output EPUB 3 Layout

```text
mimetype                  # first entry, Store (uncompressed), no extra fields, fixed 1980-01-01 DOS date
META-INF/container.xml
OEBPS/content.opf         # EPUB 3.0 package, DC/EPUB3/a11y/Calibre metadata, optional PPD="rtl"
OEBPS/toc.ncx             # EPUB 2 NCX compatibility (dtb:depth 1 or 2)
OEBPS/text/
  cover.xhtml             # only if cover is set
  toc.xhtml               # <nav epub:type="toc" role="doc-toc"> + <nav epub:type="landmarks">
  ch001.xhtml, ...        # split at #, ##, and body ---
OEBPS/styles/style.css    # optional @font-face rules + minimal base CSS
OEBPS/images/
OEBPS/fonts/              # only if fonts/ exists and contains valid body fonts
```

---

## Codebase Map

```text
main.go                      CLI entrypoint, flag parsing, subcommand dispatch
epumb_test.go               End-to-end round-trip tests + strict EPUB 3 validator

internal/epub/
  reader.go                  Container/OPF/nav/NCX reader, DRM check, XHTML expander, limits, SafeName/UniqueName
  metadata.go                OPF Dublin Core, EPUB 3, Calibre extraction + HTML description cleanup

internal/markdown/
  model.go                   Doc/Block/Run AST, RunKind/Style bitmask, zero-alloc Normalize/collapseSpaces
  frontmatter.go             Meta map + YAML subset serializer/parser (blocks, lists, quotes, key validation)
  parse.go                   Inline & block parser (containers, fences, lists, tables, footnotes, warnings)
  write.go                   Round-trip-safe Markdown serializer with escaping & block-start guards

internal/unpack/
  unpack.go                  Unpack pipeline, per-file CSS loading, image/note filtering, atomic writeOutput
  css.go                     Comment/at-rule preprocessor, simple/compound/ID/descendant/child rule engine
  walk.go                    DOM walker with push/pop ancestor stack, headings, lists, tables, <pre>
  notes.go                   Footnote detection (explicit + backlink/token heuristics) & pure extraction
  structure.go               Heading normalization, boilerplate detection, generic dropEdgeBreaks, back-matter
  lang.go                    Turkish/Latin diacritic folding, token matchers, multilingual regexes

internal/pack/
  pack.go                    Pack pipeline, EPUB ZIP writer (Store/Deflate), input FS & limits, atomic rename
  manifest.go                Localized nav labels, EPUB 3 nav/landmarks, NCX, OPF builder
  render.go                  Chapter splitter, inline/block XHTML renderer, footnote aside emission
  fonts.go                   Base CSS, font discovery, body family/variant selection, @font-face emitter
  jpeg.go                    Optional lossy JPEG recompression with ICC preservation & EXIF orientation guard
```

---

## Key Design Decisions & Invariants

- **Data safety first:** `unpack` refuses to overwrite an existing `book.md`, extracts only images reachable from kept prose/footnotes, and writes `book.md` last via `.tmp` + rename. `pack` creates missing output parent dirs, writes to a temp file in the destination dir, and atomically renames on success.
- **XHTML before HTML5 parsing:** `epub.ParseXHTML` expands non-void self-closing tags (`<title/>`, `<a id="x"/>`) while ignoring comments, CDATA, and quoted attributes before passing bytes to `golang.org/x/net/html`.
- **No silent text loss on links:** Non-footnote internal links (indexes, cross-refs, mid-paragraph anchors, >3000-char blocks) are never treated as footnotes. Footnote bodies are extracted without mutating the DOM.
- **Direction preservation:** Explicit `page-progression-direction` / `dir` on the OPF is preserved—including `direction: ltr` overrides on RTL-language (`ar`, `he`, `fa`, `ur`, ...) books. Normal LTR-language books omit `direction` to keep frontmatter clean.
- **Per-file CSS scoping:** When spine documents link stylesheets via `<link>`, each document gets only its own linked CSS + inline `<style>` rules. Otherwise all manifest CSS is loaded per document.
- **Safe JPEG optimization:** `-jpeg-quality` preserves APP2 `ICC_PROFILE` segments, skips CMYK, >50 MP, and EXIF-rotated (both `II` and `MM` byte orders) images, and keeps the original unless output shrinks by >= 10%.
- **Resource caps:** `MaxFileSize = 64 MiB`, `MaxTotalSize = 1 GiB`, `MaxEntries = 20000`, `maxSpineBytes = 256 MiB`, checked before decompression/parsing.
- **Fast hot paths:** `Normalize` (`collapseSpaces`) and `EscapeText` avoid allocations on clean strings; `walker.ancestors` uses a push/pop stack only when descendant CSS rules exist; `bestCompressMethod` probes with `flate.BestSpeed` before `BestCompression`.

---

## Supported vs. Out of Scope

| Supported | Intentionally Out of Scope |
|---|---|
| DRM-free EPUB 2/3 -> Markdown -> EPUB 3 | DRM-encrypted EPUBs (rejected) |
| LTR and RTL + explicit LTR-on-RTL override | Obfuscated fonts (IDPF/Adobe allowed, skipped on extract) |
| DC, EPUB 3, Calibre, `schema:*`, `a11y:*` metadata | Publisher custom CSS, fixed-layout, JS, audio/video, MathML |
| 2-level TOC (`#`, `##`) + in-page `###` | TOC deeper than 2 levels |
| Footnotes, nested/ordered lists, tables, code, containers | Arbitrary internal hyperlinks |
| External links (`http(s)`/`mailto`), strikethrough, `<caption>` | MathML (simplified to text with warning) |
| Images, cover, optional JPEG recompression, fonts | `<figure>`/`<figcaption>` syntax (kept as image + paragraph) |
| Landmarks, ARIA roles, reproducible builds | External Java `epubcheck` runner (Go validator runs in tests) |
