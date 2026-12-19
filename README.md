# epumb (epubmd)

**EPUB $\rightarrow$ clean Markdown archive $\rightarrow$ clean EPUB 3.**

`epumb` strips messy publisher HTML/CSS from an EPUB into a human-editable Markdown archive (`book.md` + `images/`), then compiles it back into a clean, standards-compliant EPUB 3 file.


## Installation

Requires **Go 1.26+** (the `go` directive in `go.mod`). The only external dependency is `golang.org/x/net/html`.

```sh
go mod tidy         # download dependencies and generate go.sum
go test ./...       # run unit and round-trip tests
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
| `-no-small-images` | Skip small decorative images (height $\le$ 80 px) |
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


## Generated EPUB Layout

```text
mimetype                  # stored uncompressed as the first zip entry
META-INF/container.xml
OEBPS/content.opf
OEBPS/toc.ncx
OEBPS/text/               # cover.xhtml (if set), toc.xhtml, ch001.xhtml, ...
OEBPS/styles/style.css
OEBPS/images/
OEBPS/fonts/              # included only if fonts exist in fonts/
```

- The first table of contents entry is always the book title, linking back to the cover (or first chapter).
- Placing a single font family inside `fonts/` applies it to the whole book. Font weight and style are inferred from filenames (e.g., `Book-Regular`, `Book-Bold`, `Book-Italic`, `Book-BoldItalic`).


## File Size & Compression

EPUB only permits `Store` (uncompressed) and `Deflate` compression methods. `epumb` uses maximum Deflate compression whenever it saves at least 2% (including text files), while leaving already-compressed assets stored cleanly. Since images dominate EPUB file size, use `-jpeg-quality` when you need smaller archives.


## Markdown Format

| Syntax | Meaning |
|---|---|
| `---` (top of file) | YAML frontmatter: `title`, `subtitle`, `author`, `contributor`, `language`, `series`, `series_index`, `publisher`, `date`, `identifier`, `identifiers`, `rights`, `source`, `tags` (list), `description` (supports `\|` multi-line), `cover`, plus preserved custom metadata |
| `# Heading` | Part heading (and promoted back matter such as Epilogue / Appendix) |
| `## Heading` | Chapter heading (starts a new XHTML file) |
| `### Heading` | Subheading |
| Blank line | Paragraph break |
| Trailing `\` | Hard line break inside a paragraph (`<br/>`) |
| `_italic_`, `**bold**` / `__bold__` | Italic and bold inline formatting |
| `` `code` `` | Inline code (`<code>`) |
| `<u>`, `<sup>`, `<sub>` | Underline, superscript, and subscript |
| `* * *` | Scene break |
| `---` (in body) | Explicit page / chapter file split |
| `::: epigraph` ... `:::` | Fenced block container (also supports `quote`, `center`, `right`) |
| ```` ``` ```` ... ```` ``` ```` | Preformatted / code block (`<pre><code>`) |
| `![alt](images/x.jpg)` | Image with optional `alt` text (standalone or inline) |
| `text[^1]` and `[^1]: note` | Footnote reference and definition (supports multi-line / indented paragraphs) |
| `- item` / `1. item` | Unordered (`<ul>`) and ordered (`<ol>`) list items |
| `\| a \| b \|` | Table row (supports GFM `\| --- \|` header rows and escaped `\\|`) |

Literal `*`, `_`, `` ` ``, `\`, `<tag`-like sequences, and `[^` / `![` markers in plain text are automatically escaped with `\`.


## Project Structure

```text
.
├── main.go                 # CLI entrypoint and flag parsing
├── epubmd_test.go          # Integration, round-trip, and fuzz tests
└── internal/
    ├── epub/               # EPUB container reader, DRM check, metadata, and nav/NCX TOC
    ├── markdown/           # Intermediate Doc/Block/Run model, frontmatter, parser, and writer
    ├── unpack/             # EPUB -> Markdown pipeline (CSS, DOM walker, notes, structure)
    └── pack/               # Markdown -> EPUB 3 compiler and JPEG optimizer
```


## Limitations

- **Intentionally omitted:** original publisher stylesheets, page-number anchors, non-footnote hyperlinks, drop-cap styling, and legacy inline TOC pages.
- **DRM & obfuscated fonts:** DRM-encrypted EPUBs are rejected. Obfuscated fonts (IDPF / Adobe) cannot be cleanly reused and are skipped during extraction.
- **Nested lists:** are flattened into a single-level list on unpack; Markdown has no nesting syntax here.
- **Publisher quirks:** Boilerplate and heading heuristics may occasionally misclassify unusual layouts—always inspect `book.md` and `removed.md` after unpacking.
