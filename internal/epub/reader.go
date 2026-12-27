// reader.go: Reads the EPUB container (metadata, OPF manifest, spine, EPUB 3 nav / NCX TOC)
// along with shared EPUB MIME types and filename sanitization helpers.
package epub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"image/png"
	"io"
	"net/url"
	"path"
	"slices"
	"strings"

	"golang.org/x/image/tiff"
	"golang.org/x/net/html"
)

// ============================================================================
// XHTML Preprocessing
// ============================================================================

var voidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"param": true, "source": true, "track": true, "wbr": true,
}

// isNameStart reports whether b can begin an ASCII XML/HTML element name.
func isNameStart(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// isNameChar reports whether b can continue an ASCII XML/HTML element name.
func isNameChar(b byte) bool {
	return isNameStart(b) || (b >= '0' && b <= '9') || b == '_' || b == ':' || b == '-'
}

// expandSelfClosingXHTML expands self-closing non-void XHTML tags (e.g. <title/>, <a id="x"/>)
// before lenient HTML5 parsing, while ignoring "/>" inside comments, CDATA, and quoted attributes.
func expandSelfClosingXHTML(data []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(data))

	for i := 0; i < len(data); {
		if data[i] != '<' {
			out.WriteByte(data[i])
			i++
			continue
		}

		// Copy comments verbatim.
		if bytes.HasPrefix(data[i:], []byte("<!--")) {
			end := bytes.Index(data[i+4:], []byte("-->"))
			if end < 0 {
				out.Write(data[i:])
				break
			}
			stop := i + 4 + end + 3
			out.Write(data[i:stop])
			i = stop
			continue
		}

		// Copy CDATA sections verbatim.
		if bytes.HasPrefix(data[i:], []byte("<![CDATA[")) {
			end := bytes.Index(data[i+9:], []byte("]]>"))
			if end < 0 {
				out.Write(data[i:])
				break
			}
			stop := i + 9 + end + 3
			out.Write(data[i:stop])
			i = stop
			continue
		}

		// Copy closing tags, declarations, and processing instructions verbatim.
		if i+1 >= len(data) || !isNameStart(data[i+1]) {
			out.WriteByte(data[i])
			i++
			continue
		}

		nameEnd := i + 1
		for nameEnd < len(data) && isNameChar(data[nameEnd]) {
			nameEnd++
		}
		tagName := data[i+1 : nameEnd]

		j := nameEnd
		var quote byte
		for j < len(data) {
			ch := data[j]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
				j++
				continue
			}
			if ch == '"' || ch == '\'' {
				quote = ch
				j++
				continue
			}
			if ch == '>' {
				break
			}
			j++
		}
		if j >= len(data) {
			out.Write(data[i:])
			break
		}

		// Check if the tag ends with "/>" outside quotes.
		attrsEnd := j - 1
		if attrsEnd >= nameEnd && data[attrsEnd] == '/' && !voidTags[strings.ToLower(string(tagName))] {
			attrs := bytes.TrimRight(data[nameEnd:attrsEnd], " \t\r\n")
			out.WriteByte('<')
			out.Write(tagName)
			out.Write(attrs)
			out.WriteString("></")
			out.Write(tagName)
			out.WriteByte('>')
		} else {
			out.Write(data[i : j+1])
		}
		i = j + 1
	}
	return out.Bytes()
}

// ParseXHTML expands self-closing non-void XHTML tags (e.g. <title/>, <a id="x"/>) before lenient HTML5 parsing.
func ParseXHTML(data []byte) (*html.Node, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	return html.Parse(bytes.NewReader(expandSelfClosingXHTML(data)))
}

// ============================================================================
// Archive Limits & Media Types
// ============================================================================

// Safety caps for untrusted archives. archive/zip fails with ErrFormat when an entry decompresses
// past its declared UncompressedSize64, so the declared sizes are a trustworthy upper bound.
const (
	MaxFileSize  = 64 << 20 // per archived entry
	MaxTotalSize = 1 << 30  // sum of all declared uncompressed entry sizes
	MaxEntries   = 20000    // number of entries in the archive
)

// CheckZipLimits rejects archives with too many entries or too much total uncompressed data
// (zip bombs) before any entry is decompressed.
func CheckZipLimits(files []*zip.File) error {
	return checkZipLimits(files, MaxEntries, MaxTotalSize)
}

func checkZipLimits(files []*zip.File, maxEntries int, maxTotal uint64) error {
	if len(files) > maxEntries {
		return fmt.Errorf("archive has too many entries: %d (limit %d)", len(files), maxEntries)
	}
	var total uint64
	for _, file := range files {
		total += file.UncompressedSize64
		if total > maxTotal || total < file.UncompressedSize64 { // second check guards overflow
			return fmt.Errorf("archive is too large when uncompressed (limit %d MB)", maxTotal>>20)
		}
	}
	return nil
}

// ImageTypes maps EPUB 3 core image extensions to their MIME types.
var ImageTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
}

// IsTIFFExt reports whether ext is a TIFF filename extension.
func IsTIFFExt(ext string) bool {
	ext = strings.ToLower(ext)
	return ext == ".tif" || ext == ".tiff"
}

const maxTIFFPixels = 50_000_000

// TIFFToPNG decodes a TIFF image and encodes it as PNG for EPUB 3 compatibility.
func TIFFToPNG(data []byte) ([]byte, error) {
	cfg, err := tiff.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxTIFFPixels {
		return nil, fmt.Errorf("invalid or oversized TIFF dimensions (%dx%d)", cfg.Width, cfg.Height)
	}
	img, err := tiff.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// FontTypes maps supported EPUB font extensions to their MIME types.
var FontTypes = map[string]string{
	".otf":   "font/otf",
	".ttf":   "font/ttf",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

var imageExtsByMIME = map[string]string{
	"image/jpeg":    ".jpg",
	"image/jpg":     ".jpg",
	"image/png":     ".png",
	"image/gif":     ".gif",
	"image/svg+xml": ".svg",
	"image/webp":    ".webp",
	"image/tiff":    ".tiff",
	"image/x-tiff":  ".tiff",
}

// normalizeMediaType lowercases a MIME type and strips parameters such as "; charset=utf-8".
func normalizeMediaType(raw string) string {
	mt, _, _ := strings.Cut(raw, ";")
	return strings.ToLower(strings.TrimSpace(mt))
}

// ImageExtForMIME returns a canonical lowercase extension (e.g. ".jpg") for supported EPUB image MIME types.
func ImageExtForMIME(mime string) string {
	return imageExtsByMIME[normalizeMediaType(mime)]
}

var rtlLangs = map[string]bool{
	"ar": true, "he": true, "iw": true, "fa": true, "ur": true,
	"yi": true, "ps": true, "sd": true, "ckb": true, "dv": true,
}

// IsRTL reports whether the book should be treated as right-to-left based on explicit direction or language.
func IsRTL(direction, lang string) bool {
	if dir := strings.ToLower(strings.TrimSpace(direction)); dir != "" {
		return dir == "rtl"
	}
	lang = strings.ToLower(strings.TrimSpace(lang))
	if strings.HasPrefix(lang, "ku-arab") {
		return true
	}
	primary, _, _ := strings.Cut(lang, "-")
	return rtlLangs[primary]
}

// ============================================================================
// Filename Sanitization
// ============================================================================

var windowsReservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// isASCIISafeNameRune reports whether r is safe in portable archive filenames.
func isASCIISafeNameRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
}

// SafeName restricts a filename stem to ASCII letters, digits, '-' and '_', and avoids Windows reserved device names.
func SafeName(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if isASCIISafeNameRune(r) {
			return r
		}
		return '_'
	}, s)
	if cleaned == "" {
		return "file"
	}
	if windowsReservedNames[strings.ToLower(cleaned)] {
		return "_" + cleaned
	}
	return cleaned
}

// UniqueName builds a safe filename "<stem><ext>" (or "<stem>-N<ext>") that does not collide
// case-insensitively with any entry already recorded in used, and marks the chosen name as used.
func UniqueName(used map[string]bool, stem, ext string) string {
	safe := SafeName(stem)
	name := safe + ext
	for suffix := 2; used[strings.ToLower(name)]; suffix++ {
		name = fmt.Sprintf("%s-%d%s", safe, suffix, ext)
	}
	used[strings.ToLower(name)] = true
	return name
}

// ============================================================================
// Book Container & OPF/TOC Reader
// ============================================================================

// Book holds the parsed metadata and file references of an opened EPUB archive.
type Book struct {
	Files      map[string]*zip.File
	MediaTypes map[string]string // archive path -> normalized manifest media-type
	Meta       map[string][]string
	Spine      []string
	CSS        []string
	Cover      string
	Fonts      []string
	Scrambled  map[string]bool   // obfuscated fonts listed in encryption.xml
	TOC        map[string]string // zip file path -> first TOC label
	TOCParts   map[string]bool   // zip file path -> true when TOC entry wraps child files
	closer     io.Closer
}

// MetaValue returns the first metadata value for key, or "" if absent.
func (b *Book) MetaValue(key string) string {
	if vals := b.Meta[key]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// Close releases the underlying zip archive handle.
func (b *Book) Close() error {
	return b.closer.Close()
}

// Read returns the raw bytes of an entry inside the EPUB archive.
func (b *Book) Read(name string) ([]byte, error) {
	file, ok := b.Files[name]
	if !ok {
		return nil, fmt.Errorf("not found in epub: %s", name)
	}

	if file.UncompressedSize64 > MaxFileSize {
		return nil, fmt.Errorf("file too large: %s", name)
	}

	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	data, err := io.ReadAll(io.LimitReader(reader, MaxFileSize+1))
	if err == nil && len(data) > MaxFileSize {
		err = fmt.Errorf("file too large: %s", name)
	}
	return data, err
}

// decodeXML parses an XML entry inside the EPUB into targetStruct, tolerating HTML entities.
func (b *Book) decodeXML(name string, targetStruct any) error {
	data, err := b.Read(name)
	if err != nil {
		return err
	}

	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity
	return decoder.Decode(targetStruct)
}

// Resolve converts a relative href (relative to baseFile) into an archive path and fragment.
func Resolve(baseFile, href string) (filePath, fragment string) {
	href = strings.ReplaceAll(href, "\\", "/")
	href, fragment, _ = strings.Cut(href, "#")
	if unescaped, err := url.PathUnescape(href); err == nil {
		href = unescaped
	}
	if href == "" {
		return path.Clean(strings.ReplaceAll(baseFile, "\\", "/")), fragment
	}
	if strings.HasPrefix(href, "/") {
		return strings.TrimPrefix(path.Clean(href), "/"), fragment
	}
	return path.Join(path.Dir(strings.ReplaceAll(baseFile, "\\", "/")), href), fragment
}

// OpenBook opens an EPUB file, validates that it is not DRM-locked, and reads OPF/TOC data.
func OpenBook(filePath string) (*Book, error) {
	zipReader, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, err
	}
	return newBook(&zipReader.Reader, zipReader)
}

// OpenBookReader is like OpenBook but reads the EPUB archive from r (size bytes long).
func OpenBookReader(r io.ReaderAt, size int64) (*Book, error) {
	zipReader, err := zip.NewReader(r, size)
	if err != nil {
		return nil, err
	}
	return newBook(zipReader, io.NopCloser(nil))
}

// newBook takes ownership of closer and closes it if the archive is rejected.
func newBook(zipReader *zip.Reader, closer io.Closer) (*Book, error) {
	if err := CheckZipLimits(zipReader.File); err != nil {
		closer.Close()
		return nil, err
	}

	book := &Book{
		Files:      make(map[string]*zip.File, len(zipReader.File)),
		MediaTypes: map[string]string{},
		Meta:       map[string][]string{},
		TOC:        map[string]string{},
		TOCParts:   map[string]bool{},
		Scrambled:  map[string]bool{},
		closer:     closer,
	}
	for _, file := range zipReader.File {
		cleanName := path.Clean(strings.ReplaceAll(file.Name, "\\", "/"))
		trimmed := strings.TrimPrefix(cleanName, "/")
		book.Files[cleanName] = file
		if trimmed != cleanName {
			book.Files[trimmed] = file
		}
		if cleanName != file.Name {
			book.Files[file.Name] = file
		}
	}

	opfPath, err := book.readContainer()
	if err != nil {
		book.Close()
		return nil, err
	}

	if err := book.checkEncryption(); err != nil {
		book.Close()
		return nil, err
	}

	navPath, ncxPath, err := book.readOPF(opfPath)
	if err != nil {
		book.Close()
		return nil, err
	}

	if navPath != "" {
		book.readNav(navPath)
	}
	if ncxPath != "" {
		book.readNCX(ncxPath)
	}

	return book, nil
}

// readContainer locates the OPF package file via META-INF/container.xml.
func (b *Book) readContainer() (string, error) {
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := b.decodeXML("META-INF/container.xml", &container); err != nil {
		return "", fmt.Errorf("could not read container.xml: %w", err)
	}
	if len(container.Root) == 0 {
		return "", fmt.Errorf("could not read container.xml: no rootfile found")
	}
	raw := strings.TrimSpace(container.Root[0].Path)
	if unescaped, err := url.PathUnescape(raw); err == nil {
		raw = unescaped
	}
	return strings.TrimPrefix(path.Clean(strings.ReplaceAll(raw, "\\", "/")), "/"), nil
}

// checkEncryption inspects META-INF/encryption.xml.
// Standard IDPF and Adobe font obfuscation algorithms are allowed and tracked;
// any other encryption algorithm is treated as unsupported DRM.
func (b *Book) checkEncryption() error {
	const encryptionFile = "META-INF/encryption.xml"
	if _, ok := b.Files[encryptionFile]; !ok {
		return nil
	}

	var enc struct {
		Data []struct {
			Method struct {
				Algorithm string `xml:"Algorithm,attr"`
			} `xml:"EncryptionMethod"`
			Ref struct {
				URI string `xml:"URI,attr"`
			} `xml:"CipherData>CipherReference"`
		} `xml:"EncryptedData"`
	}
	if err := b.decodeXML(encryptionFile, &enc); err != nil {
		return fmt.Errorf("could not read encryption.xml: %w", err)
	}

	for _, entry := range enc.Data {
		alg := entry.Method.Algorithm
		isFontObfuscation := alg == "http://www.idpf.org/2008/embedding" ||
			alg == "http://ns.adobe.com/pdf/enc#RC"
		if !isFontObfuscation {
			return fmt.Errorf("DRM-protected EPUBs are not supported")
		}

		uri, err := url.PathUnescape(entry.Ref.URI)
		if err != nil {
			uri = entry.Ref.URI
		}
		b.Scrambled[strings.TrimPrefix(path.Clean(strings.ReplaceAll(uri, "\\", "/")), "/")] = true
	}

	return nil
}

// readOPF parses the OPF package metadata, manifest items, and spine reading order.
func (b *Book) readOPF(opfPath string) (navPath, ncxPath string, err error) {
	var opf struct {
		UniqueID string      `xml:"unique-identifier,attr"`
		Dir      string      `xml:"dir,attr"`
		Meta     opfMetadata `xml:"metadata"`
		Items    []struct {
			ID    string `xml:"id,attr"`
			Href  string `xml:"href,attr"`
			Type  string `xml:"media-type,attr"`
			Props string `xml:"properties,attr"`
		} `xml:"manifest>item"`
		Spine struct {
			TOC  string `xml:"toc,attr"`
			PPD  string `xml:"page-progression-direction,attr"`
			Refs []struct {
				ID string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := b.decodeXML(opfPath, &opf); err != nil {
		return "", "", fmt.Errorf("could not read OPF: %w", err)
	}

	coverItemID := b.extractMetadata(opf.Meta, opf.UniqueID)

	dir := strings.ToLower(strings.TrimSpace(opf.Spine.PPD))
	if dir == "" {
		dir = strings.ToLower(strings.TrimSpace(opf.Dir))
	}
	if dir == "rtl" || (dir == "ltr" && IsRTL("", b.MetaValue("language"))) {
		b.Meta["direction"] = []string{dir}
	}

	hrefByID := make(map[string]string, len(opf.Items))

	for _, item := range opf.Items {
		itemPath, _ := Resolve(opfPath, item.Href)
		hrefByID[item.ID] = itemPath
		props := strings.Fields(item.Props)
		mt := normalizeMediaType(item.Type)
		if mt != "" {
			b.MediaTypes[itemPath] = mt
		}

		if FontTypes[strings.ToLower(path.Ext(itemPath))] != "" {
			b.Fonts = append(b.Fonts, itemPath)
		}
		if mt == "text/css" {
			b.CSS = append(b.CSS, itemPath)
		}
		coverMatch := coverItemID != "" && (item.ID == coverItemID || item.Href == coverItemID) && strings.HasPrefix(mt, "image/")
		if slices.Contains(props, "cover-image") || (b.Cover == "" && coverMatch) {
			b.Cover = itemPath
		}
		if slices.Contains(props, "nav") {
			navPath = itemPath
		}
		if mt == "application/x-dtbncx+xml" {
			ncxPath = itemPath
		}
	}

	if ncxPath == "" && opf.Spine.TOC != "" {
		ncxPath = hrefByID[opf.Spine.TOC]
	}

	// Build reading order from spine, skipping the EPUB 3 HTML nav document.
	for _, ref := range opf.Spine.Refs {
		if itemPath := hrefByID[ref.ID]; itemPath != "" && itemPath != navPath {
			b.Spine = append(b.Spine, itemPath)
		}
	}

	return navPath, ncxPath, nil
}

// ============================================================================
// TOC Reading (EPUB 3 Nav & NCX)
// ============================================================================

// readNav populates b.TOC from an EPUB 3 HTML Navigation Document (<nav epub:type="toc">).
func (b *Book) readNav(navPath string) {
	data, err := b.Read(navPath)
	if err != nil {
		return
	}
	doc, err := ParseXHTML(data)
	if err != nil {
		return
	}

	var tocNav, firstNav *html.Node
	var findNav func(*html.Node)
	findNav = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "nav" {
			if firstNav == nil {
				firstNav = n
			}
			for _, a := range n.Attr {
				key := strings.ToLower(a.Key)
				if key == "type" || strings.HasSuffix(key, ":type") {
					if slices.Contains(strings.Fields(strings.ToLower(a.Val)), "toc") {
						tocNav = n
						return
					}
				}
			}
		}
		for c := n.FirstChild; c != nil && tocNav == nil; c = c.NextSibling {
			findNav(c)
		}
	}
	findNav(doc)

	root := tocNav
	if root == nil {
		root = firstNav
	}
	if root == nil {
		return
	}

	var walkLinks func(*html.Node, string)
	walkLinks = func(n *html.Node, parentFile string) {
		curParent := parentFile
		if n.Type == html.ElementNode && n.Data == "li" {
			// Direct link of this <li> becomes the container candidate for any nested <ol>/<ul> links.
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && c.Data == "a" {
					if href := strings.TrimSpace(navHref(c)); href != "" && !strings.HasPrefix(href, "#") && !strings.Contains(href, "://") {
						curParent, _ = Resolve(navPath, href)
						break
					}
				}
			}
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			href := navHref(n)
			if href != "" && !strings.HasPrefix(href, "#") && !strings.Contains(href, "://") {
				targetFile, _ := Resolve(navPath, href)
				if label := nodePlainText(n); label != "" && b.TOC[targetFile] == "" {
					b.TOC[targetFile] = label
				}
				if parentFile != "" && targetFile != "" && targetFile != parentFile {
					b.TOCParts[parentFile] = true
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if n.Type == html.ElementNode && n.Data == "li" && c.Type == html.ElementNode && c.Data == "a" {
				walkLinks(c, parentFile)
			} else {
				walkLinks(c, curParent)
			}
		}
	}
	walkLinks(root, "")
}

func navHref(n *html.Node) string {
	for _, a := range n.Attr {
		if a.Key == "href" {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// nodePlainText concatenates all descendant text nodes and collapses whitespace runs.
func nodePlainText(n *html.Node) string {
	var buf strings.Builder
	var collect func(*html.Node)
	collect = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			buf.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
	}
	collect(n)
	return strings.Join(strings.Fields(buf.String()), " ")
}

type navPoint struct {
	Label string `xml:"navLabel>text"`
	Src   struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Points []navPoint `xml:"navPoint"`
}

// readNCX populates b.TOC with the first NCX label targeting each spine file.
func (b *Book) readNCX(ncxPath string) {
	var toc struct {
		Points []navPoint `xml:"navMap>navPoint"`
	}
	if b.decodeXML(ncxPath, &toc) != nil {
		return
	}

	var walkNav func([]navPoint, string)
	walkNav = func(points []navPoint, parentFile string) {
		for _, point := range points {
			targetFile, _ := Resolve(ncxPath, point.Src.Src)
			if label := strings.TrimSpace(point.Label); label != "" && b.TOC[targetFile] == "" {
				b.TOC[targetFile] = label
			}
			if parentFile != "" && targetFile != "" && targetFile != parentFile {
				b.TOCParts[parentFile] = true
			}
			nextParent := parentFile
			if targetFile != "" {
				nextParent = targetFile
			}
			walkNav(point.Points, nextParent)
		}
	}
	walkNav(toc.Points, "")
}
