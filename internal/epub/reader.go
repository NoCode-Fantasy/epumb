// reader.go: Reads the EPUB container (metadata, OPF manifest, spine, EPUB 3 nav / NCX TOC)
// along with shared EPUB MIME types, filename sanitization, and zip compression helpers.
package epub

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

var (
	selfCloseRe = regexp.MustCompile(`<([A-Za-z][\w:-]*)((?:\s[^<>]*?)?)\s*/>`)
	voidTags    = map[string]bool{
		"br": true, "img": true, "hr": true, "meta": true,
		"link": true, "input": true, "col": true, "wbr": true,
	}
)

// ParseXHTML expands self-closing non-void XHTML tags (e.g. <title/>, <a id="x"/>) before lenient HTML5 parsing.
func ParseXHTML(data []byte) (*html.Node, error) {
	expanded := selfCloseRe.ReplaceAllFunc(data, func(match []byte) []byte {
		g := selfCloseRe.FindSubmatch(match)
		if voidTags[strings.ToLower(string(g[1]))] {
			return match
		}
		return fmt.Appendf(nil, "<%s%s></%s>", g[1], g[2], g[1])
	})
	return html.Parse(bytes.NewReader(expanded))
}

const maxFileSize = 64 << 20 // 64 MB safety cap per archived entry

// ImageTypes maps supported EPUB image extensions to their MIME types.
var ImageTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
}

// FontTypes maps supported EPUB font extensions to their MIME types.
var FontTypes = map[string]string{
	".otf":   "font/otf",
	".ttf":   "font/ttf",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

// SafeName restricts a filename stem to letters, digits, '-' and '_'.
func SafeName(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
	if cleaned == "" {
		return "file"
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

type byteCounter int

func (c *byteCounter) Write(p []byte) (int, error) {
	*c += byteCounter(len(p))
	return len(p), nil
}

// BestMethod selects zip.Deflate if it saves at least 2% over raw size, otherwise zip.Store.
// EPUB only allows Store and Deflate compression methods.
func BestMethod(data []byte) uint16 {
	var compressed byteCounter
	writer, err := flate.NewWriter(&compressed, flate.BestCompression)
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

// Book holds the parsed metadata and file references of an opened EPUB archive.
type Book struct {
	Files     map[string]*zip.File
	Meta      map[string][]string
	Spine     []string
	CSS       []string
	Cover     string
	Fonts     []string
	Scrambled map[string]bool   // obfuscated fonts listed in encryption.xml
	TOC       map[string]string // zip file path -> first TOC label
	closer    io.Closer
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

	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	data, err := io.ReadAll(io.LimitReader(reader, maxFileSize+1))
	if err == nil && len(data) > maxFileSize {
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
	href, fragment, _ = strings.Cut(href, "#")
	if unescaped, err := url.PathUnescape(href); err == nil {
		href = unescaped
	}
	if href == "" {
		return baseFile, fragment
	}
	return path.Join(path.Dir(baseFile), href), fragment
}

// OpenBook opens an EPUB file, validates that it is not DRM-locked, and reads OPF/TOC data.
func OpenBook(filePath string) (*Book, error) {
	zipReader, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, err
	}

	book := &Book{
		Files:     make(map[string]*zip.File, len(zipReader.File)),
		Meta:      map[string][]string{},
		TOC:       map[string]string{},
		Scrambled: map[string]bool{},
		closer:    zipReader,
	}
	for _, file := range zipReader.File {
		book.Files[file.Name] = file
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
	return container.Root[0].Path, nil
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
		b.Scrambled[uri] = true
	}

	return nil
}

// readOPF parses the OPF package metadata, manifest items, and spine reading order.
func (b *Book) readOPF(opfPath string) (navPath, ncxPath string, err error) {
	var opf struct {
		UniqueID string      `xml:"unique-identifier,attr"`
		Meta     opfMetadata `xml:"metadata"`
		Items    []struct {
			ID    string `xml:"id,attr"`
			Href  string `xml:"href,attr"`
			Type  string `xml:"media-type,attr"`
			Props string `xml:"properties,attr"`
		} `xml:"manifest>item"`
		Spine struct {
			TOC  string `xml:"toc,attr"`
			Refs []struct {
				ID string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := b.decodeXML(opfPath, &opf); err != nil {
		return "", "", fmt.Errorf("could not read OPF: %w", err)
	}

	coverItemID := b.extractMetadata(opf.Meta, opf.UniqueID)

	hrefByID := make(map[string]string, len(opf.Items))

	for _, item := range opf.Items {
		itemPath, _ := Resolve(opfPath, item.Href)
		hrefByID[item.ID] = itemPath
		props := strings.Fields(item.Props)

		if FontTypes[strings.ToLower(path.Ext(itemPath))] != "" {
			b.Fonts = append(b.Fonts, itemPath)
		}
		if item.Type == "text/css" {
			b.CSS = append(b.CSS, itemPath)
		}
		if slices.Contains(props, "cover-image") || (item.ID == coverItemID && strings.HasPrefix(item.Type, "image/")) {
			b.Cover = itemPath
		}
		if slices.Contains(props, "nav") {
			navPath = itemPath
		}
		if item.Type == "application/x-dtbncx+xml" {
			ncxPath = itemPath
		}
	}

	// Build reading order from spine, skipping the EPUB 3 HTML nav document.
	for _, ref := range opf.Spine.Refs {
		if itemPath := hrefByID[ref.ID]; itemPath != "" && itemPath != navPath {
			b.Spine = append(b.Spine, itemPath)
		}
	}

	return navPath, ncxPath, nil
}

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
				if (a.Key == "epub:type" || a.Key == "type") && slices.Contains(strings.Fields(a.Val), "toc") {
					tocNav = n
					return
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

	var walkLinks func(*html.Node)
	walkLinks = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			href := ""
			for _, a := range n.Attr {
				if a.Key == "href" {
					href = strings.TrimSpace(a.Val)
					break
				}
			}
			if href != "" && !strings.HasPrefix(href, "#") && !strings.Contains(href, "://") {
				targetFile, _ := Resolve(navPath, href)
				if label := nodePlainText(n); label != "" && b.TOC[targetFile] == "" {
					b.TOC[targetFile] = label
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkLinks(c)
		}
	}
	walkLinks(root)
}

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

	var walkNav func([]navPoint)
	walkNav = func(points []navPoint) {
		for _, point := range points {
			targetFile, _ := Resolve(ncxPath, point.Src.Src)
			if label := strings.TrimSpace(point.Label); label != "" && b.TOC[targetFile] == "" {
				b.TOC[targetFile] = label
			}
			walkNav(point.Points)
		}
	}
	walkNav(toc.Points)
}
