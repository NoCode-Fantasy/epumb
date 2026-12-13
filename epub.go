// epub.go: EPUB kabını okur (OPF, spine, içindekiler).
package main

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
)

type Book struct {
	Files     map[string]*zip.File
	Meta      map[string]string
	Spine     []string
	CSS       []string
	Cover     string
	Fonts     []string
	Scrambled map[string]bool   // karıştırılmış (obfuscated) fontlar
	TOC       map[string]string // dosya -> ilk içindekiler etiketi
	closer    io.Closer
}

func (b *Book) Close() { b.closer.Close() }

func (b *Book) Read(name string) ([]byte, error) {
	f, ok := b.Files[name]
	if !ok {
		return nil, fmt.Errorf("epub içinde yok: %s", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, 64<<20+1))
	if err == nil && len(data) > 64<<20 {
		err = fmt.Errorf("dosya çok büyük: %s", name)
	}
	return data, err
}

func (b *Book) xml(name string, v any) error {
	data, err := b.Read(name)
	if err != nil {
		return err
	}
	d := xml.NewDecoder(strings.NewReader(string(data)))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	return d.Decode(v)
}

// resolve, base dosyasına göre göreli bir href'i zip içi yola çevirir.
func resolve(base, href string) (string, string) {
	href, frag, _ := strings.Cut(href, "#")
	if u, err := url.PathUnescape(href); err == nil {
		href = u
	}
	if href == "" {
		return base, frag
	}
	return path.Join(path.Dir(base), href), frag
}

type navPoint struct {
	Label string `xml:"navLabel>text"`
	Src   struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Points []navPoint `xml:"navPoint"`
}

func OpenBook(file string) (*Book, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, err
	}
	b := &Book{Files: map[string]*zip.File{}, Meta: map[string]string{}, TOC: map[string]string{}, Scrambled: map[string]bool{}, closer: z}
	for _, f := range z.File {
		b.Files[f.Name] = f
	}
	var cont struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := b.xml("META-INF/container.xml", &cont); err != nil || len(cont.Root) == 0 {
		b.Close()
		return nil, fmt.Errorf("container.xml okunamadı: %v", err)
	}
	if err := b.checkEncryption(); err != nil {
		b.Close()
		return nil, err
	}
	opfPath := cont.Root[0].Path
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
	if err := b.xml(opfPath, &opf); err != nil {
		b.Close()
		return nil, fmt.Errorf("OPF okunamadı: %w", err)
	}
	first := func(s []string) string {
		if len(s) == 0 {
			return ""
		}
		return strings.TrimSpace(s[0])
	}
	m := opf.Meta
	b.Meta["title"], b.Meta["author"], b.Meta["language"] = first(m.Title), strings.Join(m.Creator, ", "), first(m.Language)
	b.Meta["publisher"], b.Meta["identifier"] = first(m.Publisher), first(m.ID)
	coverID := ""
	for _, x := range m.Metas {
		switch x.Name {
		case "cover":
			coverID = x.Content
		case "calibre:series":
			b.Meta["series"] = x.Content
		case "calibre:series_index":
			b.Meta["series_index"] = x.Content
		}
	}
	href := map[string]string{}
	ncx, nav := "", ""
	for _, it := range opf.Items {
		p, _ := resolve(opfPath, it.Href)
		href[it.ID] = p
		if fontTypes[strings.ToLower(path.Ext(p))] != "" {
			b.Fonts = append(b.Fonts, p)
		}
		if it.Type == "text/css" {
			b.CSS = append(b.CSS, p)
		}
		if strings.Contains(it.Props, "cover-image") || (it.ID == coverID && strings.HasPrefix(it.Type, "image/")) {
			b.Cover = p
		}
		if strings.Contains(it.Props, "nav") {
			nav = p
		}
		if it.Type == "application/x-dtbncx+xml" {
			ncx = p
		}
	}
	for _, r := range opf.Spine.Refs {
		if p := href[r.ID]; p != "" && p != nav {
			b.Spine = append(b.Spine, p)
		}
	}
	var toc struct {
		Points []navPoint `xml:"navMap>navPoint"`
	}
	if ncx != "" && b.xml(ncx, &toc) == nil {
		var walk func([]navPoint)
		walk = func(ps []navPoint) {
			for _, p := range ps {
				file, _ := resolve(ncx, p.Src.Src)
				if b.TOC[file] == "" {
					b.TOC[file] = strings.TrimSpace(p.Label)
				}
				walk(p.Points)
			}
		}
		walk(toc.Points)
	}
	return b, nil
}

// checkEncryption: font karıştırma dışındaki her şifreleme DRM sayılır.
func (b *Book) checkEncryption() error {
	const name = "META-INF/encryption.xml"
	if _, ok := b.Files[name]; !ok {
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
	if err := b.xml(name, &enc); err != nil {
		return fmt.Errorf("encryption.xml okunamadı: %w", err)
	}
	for _, d := range enc.Data {
		if a := d.Method.Algorithm; a != "http://www.idpf.org/2008/embedding" && a != "http://ns.adobe.com/pdf/enc#RC" {
			return fmt.Errorf("DRM korumalı EPUB desteklenmiyor")
		}
		uri, err := url.PathUnescape(d.Ref.URI)
		if err != nil {
			uri = d.Ref.URI
		}
		b.Scrambled[uri] = true
	}
	return nil
}
