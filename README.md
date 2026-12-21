# epumb (epubmd)

**EPUB → clean Markdown archive → clean EPUB 3.**

`epumb` is a focused, single-purpose CLI tool that strips messy publisher HTML/CSS from any valid, DRM-free EPUB into a human-editable Markdown archive (`book.md` + `images/`), then compiles it back into a clean, reproducible EPUB 3 file.


## Installation

Requires **Go 1.26+**. The only external dependency is `golang.org/x/net/html`.

```sh
go test -race ./...
go build -ldflags="-s -w" .
```


## Workflow

```sh
# 1. Unpack an EPUB into a working folder (book.md, images/, removed.md)
./epubmd unpack book.epub workdir

# 2. Review and edit workdir/book.md (and inspect removed.md if needed)

# 3. Pack the folder back into a clean EPUB 3
./epubmd pack workdir book.clean.epub

# Alternatively, pack directly from a .zip archive containing book.md and images/
cd workdir && zip -r ../book.zip book.md images
./epubmd pack book.zip book.clean.epub
```

### `unpack` options

| Option | Description |
|---|---|
| `-map class=action,...` | Assign meaning to custom CSS classes: `break`, `quote`, `epigraph`, `center`, `right`, `plain`, `h1`, `h2`, `h3`, `drop` |
| `-keep-all` | Keep pages normally filtered out as boilerplate (TOC, copyright, title pages, author bios) in `book.md` |
| `-no-small-images` | Skip small decorative images (height ≤ 80 px) |
| `-fonts` | Extract un-obfuscated embedded fonts into `fonts/` |

- `unpack` prints any CSS classes without stylesheet rules alongside a short text sample to help you decide `-map` overrides.
- It refuses to overwrite an existing `book.md` so manual edits are never lost.
- Filtered boilerplate pages are saved to `removed.md` for review.

### `pack` options

| Option | Description |
|---|---|
| `-jpeg-quality N` | Recompress JPEG images at quality `N` (`1`–`95`, **lossy**; `75`–`85` is a reasonable range). Default: untouched |

- **Reproducible builds:** Set `SOURCE_DATE_EPOCH` to produce byte-for-byte identical EPUB output for identical input.
- **Safe JPEG optimization:** `-jpeg-quality` preserves embedded ICC color profiles, skips CMYK, EXIF-rotated, and >50 MP images, and keeps the original file unless recompression saves at least 10%.


## Generated EPUB 3 Layout

```text
mimetype                  # stored uncompressed as the first zip entry (no extra fields)
META-INF/container.xml
OEBPS/content.opf         # EPUB 3.0 package, DC/EPUB3/a11y/Calibre metadata, RTL PPD
OEBPS/toc.ncx             # EPUB 2 NCX compatibility (dtb:depth 1 or 2)
OEBPS/text/               # cover.xhtml (if set), toc.xhtml (TOC + landmarks), ch001.xhtml, ...
OEBPS/styles/style.css
OEBPS/images/
OEBPS/fonts/              # included only if fonts exist in fonts/
```

- Includes EPUB 3 `<nav epub:type="toc" role="doc-toc">`, `<nav epub:type="landmarks">`, and ARIA `doc-noteref` / `doc-footnote` roles.
- Supports **RTL** reading direction via `direction: rtl` in frontmatter, `page-progression-direction="rtl"` / `dir="rtl"` in input EPUBs, or auto-detection for Arabic (`ar`), Hebrew (`he`), Persian (`fa`), Urdu (`ur`), etc. Explicit `direction: ltr` overrides auto-detection.
- Preserves inline formatting (`_italic_`, `**bold**`, `` `code` ``, `<u>`, `<sup>`, `<sub>`, and footnote refs) inside headings.


## Markdown Format

| Syntax | Meaning |
|---|---|
| `---` (top of file) | YAML frontmatter: `title`, `subtitle`, `author`, `contributor`, `language`, `direction`, `series`, `series_index`, `publisher`, `date`, `identifier`, `identifiers`, `rights`, `source`, `tags`, `description`, `cover`, plus preserved `schema:*`, `a11y:*`, and custom metadata |
| `# Heading` | Part heading (and promoted back matter such as Epilogue / Appendix) |
| `## Heading` | Chapter heading (starts a new XHTML file) |
| `### Heading` | Subheading |
| Blank line | Paragraph break |
| Trailing `\` | Hard line break inside a paragraph (`<br/>`) |
| `_italic_`, `**bold**` / `__bold__` | Italic and bold inline formatting (preserved in headings too) |
| `` `code` `` | Inline code (`<code>`) |
| `<u>`, `<sup>`, `<sub>` | Underline, superscript, and subscript |
| `* * *` | Scene break |
| `---` (in body) | Explicit page / chapter file split |
| `::: epigraph` ... `:::` | Fenced block container (also supports `quote`, `center`, `right`) |
| ```` ``` ```` ... ```` ``` ```` | Preformatted / code block (`<pre><code>`) |
| `![alt](images/x.jpg)` | Image with optional `alt` text (standalone or inline) |
| `text[^1]` and `[^1]: note` | Footnote reference and definition (supports multi-line, inline formatting, images, code, and flattened tables) |
| `- item` / `1. item` | Unordered (`<ul>`) and ordered (`<ol>`) list items |
| `\| a \| b \|` | Table row (supports GFM `\| --- \|` header rows, escaped `\|`, and code spans with `\|`) |


## Supported vs. Intentionally Out of Scope

| Supported (verified by tests) | Intentionally Out of Scope |
|---|---|
| Valid DRM-free EPUB 2/3 → Markdown → EPUB 3 | DRM-encrypted EPUBs (rejected) |
| LTR and RTL (Arabic, Hebrew, Persian, Urdu, etc.) | Obfuscated fonts (skipped during extraction) |
| Full DC, EPUB 3, Calibre, `schema:*`, `a11y:*` metadata | Publisher custom CSS, fixed-layout, JS, audio/video, MathML |
| 2-level TOC (`#` Part, `##` Chapter) + `###` subheadings | TOC deeper than 2 levels (`###` stays in-page) |
| Safe footnote detection (no text loss on indexes/cross-refs) | Non-footnote internal hyperlinks (text kept, `href` dropped) |
| Inline formatting in paragraphs, lists, tables, notes, headings | Inline `<span lang="...">` attributes (book-level languages preserved) |
| Flat ordered/unordered lists, tables, code blocks, containers | Nested lists (flattened on unpack) |
| Images, cover, optional lossy JPEG recompression, fonts | Dedicated `<figure>`/`<figcaption>` syntax (kept losslessly as image + paragraph) |
| Landmarks, ARIA roles, reproducible builds | External Java `epubcheck` runner (strict Go EPUB 3 validator runs in tests) |


## Project Structure

```text
.
├── main.go                 # CLI entrypoint and flag parsing
├── epubmd_test.go          # End-to-end round-trip tests and strict EPUB 3 validator
└── internal/
    ├── epub/               # EPUB container reader, DRM check, metadata, XHTML expander, nav/NCX TOC
    ├── markdown/           # Explicit RunKind/Style/Block model, frontmatter, parser, writer
    ├── unpack/             # EPUB -> Markdown pipeline (CSS, DOM walker, notes, structure, lang)
    └── pack/               # Markdown -> EPUB 3 compiler, compression, and JPEG optimizer
```
