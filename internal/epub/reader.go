// reader.go: Reads the EPUB container (metadata, OPF manifest, spine, NCX table of contents).
package epub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
)

const maxFileSize = 64 << 20 // 64 MB safety cap per archived entry

// Book holds the parsed metadata and file references of an opened EPUB archive.
type Book struct {
	Files     map[string]*zip.File
	Meta      map[string]string
	Spine     []string
	CSS       []string
	Cover     string
	Fonts     []string
	Scrambled map[string]bool   // obfuscated fonts listed in encryption.xml
	TOC       map[string]string // zip file path -> first NCX label
	closer    io.Closer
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

// OpenBook opens an EPUB file, validates that it is not DRM-locked, and reads OPF/NCX data.
func OpenBook(filePath string) (*Book, error) {
	zipReader, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, err
	}

	book := &Book{
		Files:     make(map[string]*zip.File, len(zipReader.File)),
		Meta:      map[string]string{},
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

	ncxPath, err := book.readOPF(opfPath)
	if err != nil {
		book.Close()
		return nil, err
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
func (b *Book) readOPF(opfPath string) (ncxPath string, err error) {
	var opf struct {
		Meta struct {
			Title     []string `xml:"title"`
			Creator   []string `xml:"creator"`
			Language  []string `xml:"language"`
			Publisher []string `xml:"publisher"`
			ID        []string `xml:"identifier"`
			Metas     []struct {
				Name    string `xml:"name,attr"`
				Content string `xml:"content,attr"`
			} `xml:"meta"`
		} `xml:"metadata"`
		Items []struct {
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
		return "", fmt.Errorf("could not read OPF: %w", err)
	}

	b.Meta["title"] = firstTrimmed(opf.Meta.Title)
	b.Meta["author"] = strings.Join(opf.Meta.Creator, ", ")
	b.Meta["language"] = firstTrimmed(opf.Meta.Language)
	b.Meta["publisher"] = firstTrimmed(opf.Meta.Publisher)
	b.Meta["identifier"] = firstTrimmed(opf.Meta.ID)

	coverItemID := ""
	for _, metaTag := range opf.Meta.Metas {
		switch metaTag.Name {
		case "cover":
			coverItemID = metaTag.Content
		case "calibre:series":
			b.Meta["series"] = metaTag.Content
		case "calibre:series_index":
			b.Meta["series_index"] = metaTag.Content
		}
	}

	hrefByID := make(map[string]string, len(opf.Items))
	navPath := ""

	for _, item := range opf.Items {
		itemPath, _ := Resolve(opfPath, item.Href)
		hrefByID[item.ID] = itemPath

		if FontTypes[strings.ToLower(path.Ext(itemPath))] != "" {
			b.Fonts = append(b.Fonts, itemPath)
		}
		if item.Type == "text/css" {
			b.CSS = append(b.CSS, itemPath)
		}
		if strings.Contains(item.Props, "cover-image") || (item.ID == coverItemID && strings.HasPrefix(item.Type, "image/")) {
			b.Cover = itemPath
		}
		if strings.Contains(item.Props, "nav") {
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

	return ncxPath, nil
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
			if b.TOC[targetFile] == "" {
				b.TOC[targetFile] = strings.TrimSpace(point.Label)
			}
			walkNav(point.Points)
		}
	}
	walkNav(toc.Points)
}

func firstTrimmed(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return strings.TrimSpace(values[0])
}
