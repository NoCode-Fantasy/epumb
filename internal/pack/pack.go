// pack.go: Builds a clean EPUB 3 archive from book.md, images/, and fonts/.
//
// Archive layout:
//
//	OEBPS/content.opf, toc.ncx
//	OEBPS/text/  styles/  images/  fonts/
package pack

import (
	"archive/zip"
	"compress/flate"
	"crypto/sha1"
	"epumb/internal/epub"
	"epumb/internal/markdown"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ============================================================================
// Options & Reporting
// ============================================================================

// Options configures EPUB packing behavior.
type Options struct {
	JPEGQuality int    // 0 leaves JPEG images untouched (lossless)
	Version     string // epumb version recorded in content.opf
}

// Report summarizes the outcome of a Pack run.
type Report struct {
	Version            string   `json:"version,omitempty"`
	SourceSHA256       string   `json:"source_sha256,omitempty"`
	OutputPath         string   `json:"output_path"`
	SizeBytes          int64    `json:"size_bytes"`
	Chapters           int      `json:"chapters"`
	Images             int      `json:"images"`
	Fonts              int      `json:"fonts"`
	JPEGQuality        int      `json:"jpeg_quality,omitempty"`
	RecompressedImages int      `json:"recompressed_images,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
}

func formatSize(n int64) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.2f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// WriteSummary formats a deterministic human-readable pack summary to w.
func (r *Report) WriteSummary(w io.Writer) {
	fmt.Fprintf(w, "Packed -> %s (%s)\n", r.OutputPath, formatSize(r.SizeBytes))
	fmt.Fprintf(w, "  Content : %d chapters, %d images, %d fonts\n", r.Chapters, r.Images, r.Fonts)
	if r.JPEGQuality > 0 {
		fmt.Fprintf(w, "  JPEG    : %d recompressed (quality %d)\n", r.RecompressedImages, r.JPEGQuality)
	}
	if r.SourceSHA256 != "" {
		fmt.Fprintf(w, "  Source  : sha256:%s\n", r.SourceSHA256)
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintf(w, "\nWarnings (%d):\n", len(r.Warnings))
		for _, msg := range r.Warnings {
			fmt.Fprintf(w, "  - %s\n", msg)
		}
	}
}

// ============================================================================
// ZIP Writer & Compression
// ============================================================================

// ZIP stores local time as a DOS date/time. A zero date means "1980-00-00", which is invalid and
// shows up as garbage in some tools, so every entry gets a fixed, valid 1980-01-01 00:00 instead.
// Setting the DOS fields directly (rather than FileHeader.Modified) keeps entries free of
// extra fields and the archive reproducible.
const (
	dosDate1980 = 1<<5 | 1 // year 1980 (0), month 1, day 1
	dosTimeZero = 0
)

type byteCounter int

func (c *byteCounter) Write(p []byte) (int, error) {
	*c += byteCounter(len(p))
	return len(p), nil
}

// bestCompressMethod selects zip.Deflate if it saves at least 2% over raw size, otherwise zip.Store.
// Probing with BestSpeed avoids slow double-compression on already-compressed assets.
// EPUB only allows Store and Deflate compression methods.
func bestCompressMethod(data []byte) uint16 {
	var compressed byteCounter
	writer, err := flate.NewWriter(&compressed, flate.BestSpeed)
	if err != nil {
		return zip.Store
	}
	if _, err := writer.Write(data); err != nil || writer.Close() != nil {
		return zip.Store
	}
	if int(compressed) < len(data)*98/100 {
		return zip.Deflate
	}
	return zip.Store
}

// resolveDirection returns "rtl" for RTL books, "ltr" only for an explicit LTR override
// on an RTL-language book (so normal LTR books omit direction attributes), or "".
func resolveDirection(meta markdown.Meta) string {
	dir := meta.Get("direction")
	lang := meta.Get("language")
	if epub.IsRTL(dir, lang) {
		return "rtl"
	}
	if strings.EqualFold(strings.TrimSpace(dir), "ltr") && epub.IsRTL("", lang) {
		return "ltr"
	}
	return ""
}

// epubWriter writes entries to a zip archive and latches the first error encountered.
type epubWriter struct {
	zip *zip.Writer
	err error
}

func newEPUBWriter(out io.Writer) *epubWriter {
	writer := &epubWriter{zip: zip.NewWriter(out)}
	writer.zip.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, flate.BestCompression)
	})

	// EPUB spec requires "mimetype" to be the very first entry, stored uncompressed with no extra fields.
	mimetypeHeader := &zip.FileHeader{
		Name:               "mimetype",
		Method:             zip.Store,
		ModifiedDate:       dosDate1980,
		ModifiedTime:       dosTimeZero,
		CRC32:              0x2cab616f,
		CompressedSize64:   20,
		UncompressedSize64: 20,
	}
	entryWriter, err := writer.zip.CreateRaw(mimetypeHeader)
	if err == nil {
		_, err = io.WriteString(entryWriter, "application/epub+zip")
	}
	writer.err = err
	return writer
}

func (e *epubWriter) writeBytes(name string, data []byte, method uint16) {
	if e.err != nil {
		return
	}
	entryWriter, err := e.zip.CreateHeader(&zip.FileHeader{
		Name:         name,
		Method:       method,
		ModifiedDate: dosDate1980,
		ModifiedTime: dosTimeZero,
	})
	if err == nil {
		_, err = entryWriter.Write(data)
	}
	e.err = err
}

func (e *epubWriter) writeText(name, content string) {
	e.writeBytes(name, []byte(content), zip.Deflate)
}

// ============================================================================
// Input Filesystem & Limits
// ============================================================================

// unwrapZipRoot returns a sub-FS when a zip archive wraps book.md inside a single top-level directory.
func unwrapZipRoot(zipReader *zip.ReadCloser) fs.FS {
	top := ""
	for _, f := range zipReader.File {
		name := strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")
		if name == "" || name == "." {
			continue
		}
		first, _, hasSlash := strings.Cut(name, "/")
		if first == "__MACOSX" {
			continue
		}
		if !hasSlash && !f.FileInfo().IsDir() {
			return zipReader
		}
		if top == "" {
			top = first
		} else if first != top {
			return zipReader
		}
	}
	if top != "" {
		if _, err := fs.Stat(zipReader, top+"/book.md"); err == nil {
			if sub, err := fs.Sub(zipReader, top); err == nil {
				return sub
			}
		}
	}
	return zipReader
}

// openInputFS opens either a directory or a .zip archive (enforcing zip safety limits).
func openInputFS(inputPath string) (fs.FS, io.Closer, error) {
	if strings.HasSuffix(strings.ToLower(inputPath), ".zip") {
		zipReader, err := zip.OpenReader(inputPath)
		if err != nil {
			return nil, nil, err
		}
		if err := epub.CheckZipLimits(zipReader.File); err != nil {
			zipReader.Close()
			return nil, nil, fmt.Errorf("%s: %w", inputPath, err)
		}
		if _, err := fs.Stat(zipReader, "book.md"); errors.Is(err, fs.ErrNotExist) {
			return unwrapZipRoot(zipReader), zipReader, nil
		}
		return zipReader, zipReader, nil
	}
	return os.DirFS(inputPath), io.NopCloser(nil), nil
}

// readInputFile reads name from fsys, refusing files larger than epub.MaxFileSize
// so a hostile input archive or directory cannot exhaust memory.
func readInputFile(fsys fs.FS, name string) ([]byte, error) {
	return readLimited(fsys, name, epub.MaxFileSize)
}

func readLimited(fsys fs.FS, name string, limit int64) ([]byte, error) {
	file, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	if info, err := file.Stat(); err == nil && info.Size() > limit {
		return nil, fmt.Errorf("file too large: %s (limit %d MB)", name, limit>>20)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("file too large: %s (limit %d MB)", name, limit>>20)
	}
	return data, err
}

// ============================================================================
// Pack Pipeline
// ============================================================================

type bookInfo struct {
	meta    markdown.Meta
	title   string
	lang    string
	dir     string
	id      string
	cover   string
	fonts   []string
	fontCSS string
}

func readBookMD(inputFS fs.FS, inputPath string) (markdown.Doc, error) {
	mdBytes, err := readInputFile(inputFS, "book.md")
	if errors.Is(err, fs.ErrNotExist) {
		return markdown.Doc{}, fmt.Errorf("book.md not found in %s: %w", inputPath, err)
	}
	if err != nil {
		return markdown.Doc{}, fmt.Errorf("could not read book.md in %s: %w", inputPath, err)
	}
	return markdown.ParseMD(string(mdBytes)), nil
}

func newBookInfo(meta markdown.Meta, version string) (bookInfo, error) {
	if version != "" {
		meta.Set("epumb_version", version)
	}

	title := meta.Get("title")
	if title == "" {
		return bookInfo{}, fmt.Errorf("missing title in book.md frontmatter")
	}

	lang := meta.Get("language")
	if lang == "" {
		lang = "und"
	}

	bookID := meta.Get("identifier")
	if bookID == "" {
		bookID = fmt.Sprintf("urn:sha1:%x", sha1.Sum([]byte(title+strings.Join(meta.Values("author"), ", "))))
	}

	return bookInfo{
		meta:  meta,
		title: title,
		lang:  lang,
		dir:   resolveDirection(meta),
		id:    bookID,
	}, nil
}

// Pack compiles a directory or .zip archive containing book.md into an EPUB 3 file.
func Pack(inputPath, outputPath string, opt Options) (*Report, error) {
	if !strings.EqualFold(filepath.Ext(outputPath), ".epub") {
		return nil, fmt.Errorf("output path must end with .epub: %s", outputPath)
	}

	inputFS, closer, err := openInputFS(inputPath)
	if err != nil {
		return nil, err
	}
	defer closer.Close()

	doc, err := readBookMD(inputFS, inputPath)
	if err != nil {
		return nil, err
	}

	p := newPacker(doc)
	for _, w := range p.doc.Warn {
		if strings.Contains(w, "unclosed <!-- comment") {
			return nil, fmt.Errorf("book.md: %s", w)
		}
	}

	b, err := newBookInfo(p.doc.Meta, opt.Version)
	if err != nil {
		return nil, err
	}
	if coverSrc := b.meta.Get("cover"); coverSrc != "" {
		// Register cover first so it owns "images/cover.*" if filenames collide.
		b.cover = p.registerImage(coverSrc)
	}

	chapters := p.chapters()
	if len(chapters) == 0 {
		return nil, fmt.Errorf("no content found in book.md")
	}

	fontFiles, err := discoverFonts(inputFS)
	if err != nil {
		return nil, err
	}
	b.fontCSS, b.fonts = p.fontCSS(fontFiles)

	sizeBytes, shrunkCount, err := p.writeArchive(outputPath, inputFS, opt, b, chapters)
	if err != nil {
		return nil, err
	}

	return &Report{
		Version:            opt.Version,
		SourceSHA256:       b.meta.Get("epumb_source_sha256"),
		OutputPath:         outputPath,
		SizeBytes:          sizeBytes,
		Chapters:           len(chapters),
		Images:             len(p.images),
		Fonts:              len(b.fonts),
		JPEGQuality:        opt.JPEGQuality,
		RecompressedImages: shrunkCount,
		Warnings:           p.doc.Warn,
	}, nil
}

func (p *packer) writeArchive(outputPath string, inputFS fs.FS, opt Options, b bookInfo, chapters []*chapter) (size int64, recompressed int, err error) {
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return 0, 0, err
	}

	// Create temporary output file; defers run LIFO so tmpFile closes before removal on error.
	tmpFile, err := os.CreateTemp(filepath.Dir(outputPath), ".epumb-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()

	writer := newEPUBWriter(tmpFile)
	recompressed, err = p.writeContent(writer, inputFS, opt, b, chapters)
	if err != nil {
		return 0, 0, err
	}

	size, err = finalizeArchive(writer, tmpFile, outputPath)
	return size, recompressed, err
}

func (p *packer) writeContent(writer *epubWriter, inputFS fs.FS, opt Options, b bookInfo, chapters []*chapter) (recompressed int, err error) {
	writer.writeText("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	writer.writeText("OEBPS/styles/style.css", b.fontCSS+baseCSS)

	opf := &opfBuilder{writer: writer, lang: b.lang, dir: b.dir}
	opf.addManifestItem("css", "styles/style.css", "text/css", "")

	coverImgID, shrunkCount, err := p.packImages(inputFS, opf, opt, b.cover)
	if err != nil {
		return 0, err
	}
	if err := packFonts(inputFS, opf, b.fonts); err != nil {
		return 0, err
	}

	firstPageHref := chapters[0].file
	hasCover := b.cover != ""
	if hasCover {
		firstPageHref = "cover.xhtml"
		coverBody := fmt.Sprintf("<div class=\"cover\"><img src=\"../%s\" alt=\"%s\"/></div>\n",
			escapeXML(b.cover), escapeXML(b.title))
		opf.addXHTMLToSpine("cover", firstPageHref, coverBody, b.title, "")
	}

	tocEntries := buildTOCEntries(b.title, firstPageHref, chapters)
	labels := labelsForLang(b.lang)

	opf.addXHTMLToSpine("nav", "toc.xhtml", renderNavXHTML(labels, tocEntries, hasCover, chapters[0].file), labels.toc, "nav")

	writer.writeText("OEBPS/toc.ncx", renderNCX(b.id, b.title, tocEntries))
	opf.addManifestItem("ncx", "toc.ncx", "application/x-dtbncx+xml", "")

	for idx, ch := range chapters {
		pageTitle := ch.title
		if pageTitle == "" {
			pageTitle = b.title
		}
		opf.addXHTMLToSpine(fmt.Sprintf("c%d", idx), ch.file, ch.body.String(), pageTitle, "")
	}

	writer.writeText("OEBPS/content.opf", opf.renderOPF(b.id, b.title, b.meta, coverImgID))
	return shrunkCount, nil
}

// ============================================================================
// Asset Packing & Finalization
// ============================================================================

// assetCompressMethod skips fruitless Deflate trials on already-compressed media formats.
func assetCompressMethod(mediaType string, data []byte) uint16 {
	switch mediaType {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "font/woff", "font/woff2":
		return zip.Store
	default:
		return bestCompressMethod(data)
	}
}

// packImages reads, optionally recompresses JPEGs, manifests, and writes all referenced images.
func (p *packer) packImages(inputFS fs.FS, opf *opfBuilder, opt Options, coverOutName string) (coverImgID string, shrunkCount int, err error) {
	for idx, srcPath := range p.images {
		outName := p.names[srcPath]
		mediaType := epub.ImageTypes[path.Ext(outName)]
		if mediaType == "" {
			return "", 0, fmt.Errorf("unsupported image format for EPUB: %s", srcPath)
		}

		cleanSrc := path.Clean(strings.ReplaceAll(srcPath, "\\", "/"))
		data, err := readInputFile(inputFS, cleanSrc)
		if err != nil {
			return "", 0, fmt.Errorf("could not read image: %s: %w", srcPath, err)
		}
		if epub.IsTIFFExt(path.Ext(srcPath)) {
			data, err = epub.TIFFToPNG(data)
			if err != nil {
				return "", 0, fmt.Errorf("could not convert TIFF image: %s: %w", srcPath, err)
			}
		}

		if opt.JPEGQuality > 0 && mediaType == "image/jpeg" {
			if recompressed, ok := recompressJPEG(data, opt.JPEGQuality); ok {
				data = recompressed
				shrunkCount++
			}
		}

		imgID := fmt.Sprintf("img%d", idx)
		props := ""
		if outName == coverOutName {
			props = "cover-image"
			coverImgID = imgID
		}
		opf.addManifestItem(imgID, outName, mediaType, props)
		opf.writer.writeBytes("OEBPS/"+outName, data, assetCompressMethod(mediaType, data))
	}
	return coverImgID, shrunkCount, nil
}

// packFonts reads, manifests, and writes the selected body font files into OEBPS/fonts/.
func packFonts(inputFS fs.FS, opf *opfBuilder, fontFiles []string) error {
	for idx, fontName := range fontFiles {
		data, err := readInputFile(inputFS, "fonts/"+fontName)
		if err != nil {
			return err
		}
		mediaType := epub.FontTypes[strings.ToLower(path.Ext(fontName))]
		opf.addManifestItem(fmt.Sprintf("font%d", idx), "fonts/"+fontName, mediaType, "")
		opf.writer.writeBytes("OEBPS/fonts/"+fontName, data, assetCompressMethod(mediaType, data))
	}
	return nil
}

// finalizeArchive closes the zip stream, sets mode 0644, and atomically renames into outputPath.
func finalizeArchive(writer *epubWriter, tmpFile *os.File, outputPath string) (int64, error) {
	if writer.err != nil {
		return 0, writer.err
	}
	if err := writer.zip.Close(); err != nil {
		return 0, err
	}
	info, err := tmpFile.Stat()
	if err != nil {
		return 0, err
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		return 0, err
	}
	if err := tmpFile.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpFile.Name(), outputPath); err != nil {
		return 0, err
	}
	return info.Size(), nil
}
