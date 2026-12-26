package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"epumb/internal/epub"
	"epumb/internal/pack"
	"epumb/internal/unpack"
	"image"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func writeTestZip(t *testing.T, zipPath string, files map[string]string) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func generateNoiseJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = uint8(rand.IntN(256))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func messyBookFiles(encryptionXML string) map[string]string {
	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>Sample: Book</title><language>en</language></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/><item id="c" href="c.html" media-type="application/xhtml+xml"/>
<item id="s" href="s.css" media-type="text/css"/></manifest><spine><itemref idref="c"/><itemref idref="a"/></spine></package>`,
		"O/s.css":  `.it{font-style:italic} .dc{float:left;font-weight:bold} .ep{margin:1em 2em;font-style:italic}`,
		"O/c.html": `<html><body><p>Copyright notice</p></body></html>`,
		"O/a.html": `<html><head><title/></head><body><div class="ep"><p>Epigraph</p></div><h2>FIRST</h2>
<p><a id="p1"/><span class="dc">A</span>n <span class="it">italic</span> word<a href="#n1">1</a></p>
<p class="extract">New scene</p><aside id="n1"><p><a href="#x">1</a> Footnote text</p></aside></body></html>`,
	}
	if encryptionXML != "" {
		files["META-INF/encryption.xml"] = encryptionXML
	}
	return files
}

var cssURLRe = regexp.MustCompile(`url\(["']?([^"')]+)["']?\)`)

// validateEPUB3 performs strict EPUB 3.3 / OCF / OPF / NAV / NCX / XHTML / CSS checks on epubPath.
func validateEPUB3(t *testing.T, epubPath string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		t.Fatalf("open epub: %v", err)
	}
	defer zr.Close()

	if len(zr.File) == 0 {
		t.Fatal("empty epub archive")
	}
	first := zr.File[0]
	if first.Name != "mimetype" || first.Method != zip.Store || len(first.Extra) != 0 {
		t.Fatalf("invalid mimetype entry: name=%q method=%d extra=%d", first.Name, first.Method, len(first.Extra))
	}

	files := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		if y, m, d := f.Modified.Date(); y != 1980 || m != 1 || d != 1 {
			t.Errorf("%s: invalid DOS date %v", f.Name, f.Modified)
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			t.Errorf("%s: unsupported zip method %d", f.Name, f.Method)
		}
		r, err := f.Open()
		if err != nil {
			t.Fatalf("%s: open: %v", f.Name, err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatalf("%s: read: %v", f.Name, err)
		}
		if _, dup := files[f.Name]; dup {
			t.Errorf("duplicate zip entry: %s", f.Name)
		}
		files[f.Name] = data

		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".xhtml") || strings.HasSuffix(f.Name, ".opf") || strings.HasSuffix(f.Name, ".ncx") {
			dec := xml.NewDecoder(bytes.NewReader(data))
			for {
				if _, err := dec.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Errorf("%s: malformed XML: %v", f.Name, err)
					break
				}
			}
		}
	}
	if string(files["mimetype"]) != "application/epub+zip" {
		t.Errorf("mimetype content = %q", files["mimetype"])
	}

	// Container.xml
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
			Type string `xml:"media-type,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(files["META-INF/container.xml"], &container); err != nil || len(container.Root) != 1 {
		t.Fatalf("invalid container.xml: %v", err)
	}
	opfPath := container.Root[0].Path
	if container.Root[0].Type != "application/oebps-package+xml" {
		t.Errorf("container media-type = %q", container.Root[0].Type)
	}

	// OPF 3.0 package
	var opf struct {
		Version  string `xml:"version,attr"`
		UniqueID string `xml:"unique-identifier,attr"`
		Meta     struct {
			Elems []struct {
				XMLName xml.Name
				ID      string `xml:"id,attr"`
				Prop    string `xml:"property,attr"`
				Value   string `xml:",chardata"`
			} `xml:",any"`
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
				IDRef string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(files[opfPath], &opf); err != nil {
		t.Fatalf("parse OPF: %v", err)
	}
	if opf.Version != "3.0" {
		t.Errorf("OPF version = %q, want 3.0", opf.Version)
	}

	var hasUID, hasTitle, hasLang, hasModified bool
	for _, e := range opf.Meta.Elems {
		switch {
		case e.XMLName.Local == "identifier" && e.ID == opf.UniqueID && strings.TrimSpace(e.Value) != "":
			hasUID = true
		case e.XMLName.Local == "title" && strings.TrimSpace(e.Value) != "":
			hasTitle = true
		case e.XMLName.Local == "language" && strings.TrimSpace(e.Value) != "":
			hasLang = true
		case e.XMLName.Local == "meta" && e.Prop == "dcterms:modified" && strings.TrimSpace(e.Value) != "":
			hasModified = true
		}
	}
	if !hasUID || !hasTitle || !hasLang || !hasModified {
		t.Errorf("OPF missing required metadata: uid=%v title=%v lang=%v modified=%v", hasUID, hasTitle, hasLang, hasModified)
	}

	manifestPaths := map[string]bool{}
	itemByID := map[string]string{}
	navCount, navPath, ncxPath := 0, "", ""
	for _, it := range opf.Items {
		if _, dup := itemByID[it.ID]; dup {
			t.Errorf("duplicate manifest id %q", it.ID)
		}
		target, _ := epub.Resolve(opfPath, it.Href)
		itemByID[it.ID] = target
		manifestPaths[target] = true
		if _, ok := files[target]; !ok {
			t.Errorf("manifest item %q missing from archive: %s", it.ID, target)
		}
		props := strings.Fields(it.Props)
		if slices.Contains(props, "nav") {
			navCount++
			navPath = target
		}
		if it.Type == "application/x-dtbncx+xml" {
			ncxPath = target
		}
	}
	if navCount != 1 {
		t.Errorf("expected exactly 1 nav document, got %d", navCount)
	}

	// No orphan files outside mimetype, META-INF/, and OPF
	for name := range files {
		if name == "mimetype" || name == opfPath || strings.HasPrefix(name, "META-INF/") {
			continue
		}
		if !manifestPaths[name] {
			t.Errorf("orphan file not listed in OPF manifest: %s", name)
		}
	}

	// Spine validity
	if len(opf.Spine.Refs) == 0 {
		t.Error("empty spine")
	}
	for _, ref := range opf.Spine.Refs {
		if _, ok := itemByID[ref.IDRef]; !ok {
			t.Errorf("spine references unknown manifest id %q", ref.IDRef)
		}
	}

	// Parse all XHTML docs, verify unique IDs, collect ID sets
	idsByFile := map[string]map[string]bool{}
	xhtmlDocs := map[string]*html.Node{}
	for name, data := range files {
		if !strings.HasSuffix(name, ".xhtml") {
			continue
		}
		doc, err := html.Parse(bytes.NewReader(data))
		if err != nil {
			t.Errorf("%s: html parse: %v", name, err)
			continue
		}
		xhtmlDocs[name] = doc
		idSet := map[string]bool{}
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if n.Type == html.ElementNode {
				for _, a := range n.Attr {
					if a.Key == "id" && a.Val != "" {
						if idSet[a.Val] {
							t.Errorf("%s: duplicate id %q", name, a.Val)
						}
						idSet[a.Val] = true
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(doc)
		idsByFile[name] = idSet
	}

	// Verify all internal href/src links and fragments resolve
	hasLandmarks := false
	for name, doc := range xhtmlDocs {
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if n.Type == html.ElementNode {
				if name == navPath && n.Data == "nav" {
					for _, a := range n.Attr {
						if a.Key == "epub:type" && slices.Contains(strings.Fields(a.Val), "landmarks") {
							hasLandmarks = true
						}
					}
				}
				var refAttr string
				switch n.Data {
				case "a", "link":
					refAttr = "href"
				case "img":
					refAttr = "src"
				}
				if refAttr != "" {
					for _, a := range n.Attr {
						if a.Key != refAttr || a.Val == "" || strings.Contains(a.Val, "://") || strings.HasPrefix(strings.ToLower(a.Val), "mailto:") {
							continue
						}
						targetFile, frag := epub.Resolve(name, a.Val)
						if _, ok := files[targetFile]; !ok {
							t.Errorf("%s: broken %s target %q -> %s", name, refAttr, a.Val, targetFile)
						} else if frag != "" && strings.HasSuffix(targetFile, ".xhtml") && !idsByFile[targetFile][frag] {
							t.Errorf("%s: broken fragment %q -> %s#%s", name, a.Val, targetFile, frag)
						}
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(doc)
	}
	if !hasLandmarks {
		t.Errorf("%s: missing <nav epub:type=\"landmarks\">", navPath)
	}

	// Verify CSS url(...) references resolve
	for name, data := range files {
		if !strings.HasSuffix(name, ".css") {
			continue
		}
		for _, m := range cssURLRe.FindAllStringSubmatch(string(data), -1) {
			target := path.Join(path.Dir(name), m[1])
			if _, ok := files[target]; !ok {
				t.Errorf("%s: broken CSS url(%q) -> %s", name, m[1], target)
			}
		}
	}

	// Verify NCX src references resolve
	if ncxPath != "" {
		type ncxPoint struct {
			PlayOrder string `xml:"playOrder,attr"`
			Src       struct {
				Src string `xml:"src,attr"`
			} `xml:"content"`
			Points []ncxPoint `xml:"navPoint"`
		}
		var ncx struct {
			Head []struct {
				Name    string `xml:"name,attr"`
				Content string `xml:"content,attr"`
			} `xml:"head>meta"`
			Points []ncxPoint `xml:"navMap>navPoint"`
		}
		if err := xml.Unmarshal(files[ncxPath], &ncx); err != nil {
			t.Fatalf("parse NCX: %v", err)
		}
		var check func([]ncxPoint)
		check = func(pts []ncxPoint) {
			for _, p := range pts {
				target, _ := epub.Resolve(ncxPath, p.Src.Src)
				if _, ok := files[target]; !ok {
					t.Errorf("NCX broken src %q -> %s", p.Src.Src, target)
				}
				check(p.Points)
			}
		}
		check(ncx.Points)
	}

	return files
}

func TestEndToEndFictionRoundTripAndReproducible(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	dir := t.TempDir()
	inEPUB := filepath.Join(dir, "fiction.epub")
	workDir := filepath.Join(dir, "work")
	out1 := filepath.Join(dir, "out1.epub")
	out2 := filepath.Join(dir, "out2.epub")
	coverJPG := generateNoiseJPEG(t)

	writeTestZip(t, inEPUB, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="pub-id">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
  <dc:title id="t1">The Way of Kings</dc:title>
  <dc:title id="t2">Book One</dc:title>
  <meta refines="#t2" property="title-type">subtitle</meta>
  <dc:creator>Brandon Sanderson</dc:creator>
  <dc:creator>Co-Author</dc:creator>
  <dc:contributor>Isaac Stewart</dc:contributor>
  <dc:language>en</dc:language>
  <dc:publisher>Tor Books</dc:publisher>
  <dc:date opf:event="modification">2022-01-01</dc:date>
  <dc:date opf:event="publication">2010-08-31</dc:date>
  <dc:identifier opf:scheme="ISBN">9780765326355</dc:identifier>
  <dc:identifier id="pub-id">urn:uuid:11111111-2222-3333-4444-555555555555</dc:identifier>
  <dc:subject>Fantasy</dc:subject>
  <dc:subject>Epic Fantasy</dc:subject>
  <dc:description>&lt;p&gt;Roshar is a world of stone and storms.&lt;/p&gt;&lt;p&gt;Tempests sweep&lt;br/&gt;the rocky terrain.&lt;/p&gt;</dc:description>
  <dc:rights>Copyright 2010</dc:rights>
  <dc:source>Print Edition</dc:source>
  <meta property="belongs-to-collection" id="c1">The Stormlight Archive</meta>
  <meta refines="#c1" property="collection-type">series</meta>
  <meta refines="#c1" property="group-position">1</meta>
  <meta name="calibre:rating" content="10"/>
  <meta property="schema:accessMode">textual</meta>
  <meta property="a11y:certifiedBy">Example</meta>
  <meta name="Sigil version" content="1.9.0"/>
</metadata>
<manifest>
  <item id="cov" href="images/cover.jpg" media-type="image/jpeg" properties="cover-image"/>
  <item id="f1" href="fonts/Book-BoldIt.otf" media-type="font/otf"/>
  <item id="s" href="style.css" media-type="text/css"/>
  <item id="p1" href="p1.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>
  <item id="ep" href="ep.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="p1"/><itemref idref="c1"/><itemref idref="ep"/></spine>
</package>`,
		"OEBPS/style.css":             `.epi p { font-style: italic; margin: 1em 2em } .drop { float: left; font-weight: bold }`,
		"OEBPS/images/cover.jpg":      string(coverJPG),
		"OEBPS/fonts/Book-BoldIt.otf": "fontbytes",
		"OEBPS/p1.xhtml":              `<html><body><h1 class="part">Part I</h1></body></html>`,
		"OEBPS/c1.xhtml": `<html><body>
<h2 class="departure">The <em>Departure</em></h2>
<div class="epi"><p>An epigraph.</p></div>
<p><span class="drop">S</span>zeth wore white<a epub:type="noteref" href="#fn1">1</a>.</p>
<p class="quote-box">Quoted passage.</p>
<p>&nbsp;</p>
<p>After break.</p>
<aside id="fn1" epub:type="footnote"><p><a href="#r1">1</a> Important footnote.</p></aside>
</body></html>`,
		"OEBPS/ep.xhtml": `<html><body><h2>Epilogue</h2><p>The end.</p></body></html>`,
	})

	if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{Fonts: true, Version: "0.2.1"}); err != nil {
		t.Fatal(err)
	}
	rawIn, err := os.ReadFile(inEPUB)
	if err != nil {
		t.Fatal(err)
	}
	inSum := sha256.Sum256(rawIn)
	wantInSHA := hex.EncodeToString(inSum[:])
	md := readTestFile(t, filepath.Join(workDir, "book.md"))
	for _, want := range []string{
		"# Part I\n",
		"## The _Departure_\n",
		"::: epigraph\n\nAn epigraph.\n\n:::",
		"Szeth wore white[^1].",
		"::: quote\n\nQuoted passage.\n\n:::",
		"* * *",
		"# Epilogue\n",
		"[^1]: Important footnote.",
		"a11y:certifiedBy: Example",
		"epumb_version: 0.2.1",
		"epumb_source_sha256: " + wantInSHA,
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in book.md:\n%s", want, md)
		}
	}

	for _, out := range []string{out1, out2} {
		if _, err := pack.Pack(workDir, out, pack.Options{Version: "0.2.2"}); err != nil {
			t.Fatal(err)
		}
	}
	if readTestFile(t, out1) != readTestFile(t, out2) {
		t.Error("packed EPUB is not byte-for-byte reproducible")
	}

	files := validateEPUB3(t, out1)
	if !strings.Contains(string(files["OEBPS/styles/style.css"]), "font-weight: bold; font-style: italic") {
		t.Errorf("expected bold italic @font-face rule:\n%s", files["OEBPS/styles/style.css"])
	}
	if !strings.Contains(string(files["OEBPS/text/toc.xhtml"]), "cover.xhtml") {
		t.Error("expected cover link in TOC")
	}

	reopened, err := epub.OpenBook(out1)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.MetaValue("title") != "The Way of Kings" ||
		reopened.MetaValue("subtitle") != "Book One" ||
		reopened.MetaValue("series") != "The Stormlight Archive" ||
		reopened.MetaValue("a11y:certifiedBy") != "Example" ||
		reopened.MetaValue("schema:accessMode") != "textual" ||
		reopened.MetaValue("epumb_version") != "0.2.2" ||
		reopened.MetaValue("epumb_source_sha256") != wantInSHA ||
		!slices.Equal(reopened.Meta["author"], []string{"Brandon Sanderson", "Co-Author"}) ||
		!slices.Equal(reopened.Meta["tags"], []string{"Fantasy", "Epic Fantasy"}) {
		t.Errorf("metadata round-trip mismatch: %+v", reopened.Meta)
	}

	// Re-unpacking the packed EPUB overwrites provenance keys cleanly instead of duplicating them.
	reunpackedDir := filepath.Join(dir, "work_reunpack")
	if _, err := unpack.Unpack(out1, reunpackedDir, unpack.Options{Version: "0.2.3"}); err != nil {
		t.Fatal(err)
	}
	reMD := readTestFile(t, filepath.Join(reunpackedDir, "book.md"))
	if strings.Count(reMD, "epumb_version:") != 1 || !strings.Contains(reMD, "epumb_version: 0.2.3\n") {
		t.Errorf("expected single overwritten epumb_version on re-unpack:\n%s", reMD)
	}
	if strings.Count(reMD, "epumb_source_sha256:") != 1 {
		t.Errorf("expected single overwritten epumb_source_sha256 on re-unpack:\n%s", reMD)
	}
}

func TestEndToEndNonFictionAndRTLAndMessyTorture(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")

	t.Run("nonfiction index multiline code tables lists figures", func(t *testing.T) {
		dir := t.TempDir()
		inEPUB := filepath.Join(dir, "nf.epub")
		workDir := filepath.Join(dir, "work")
		outEPUB := filepath.Join(dir, "out.epub")

		writeTestZip(t, inEPUB, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
			"O/b.opf": `<package version="3.0"><metadata><dc:title>Systems</dc:title><dc:language>en</dc:language><meta property="a11y:certifiedBy">QA</meta></metadata>
<manifest>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="ix" href="index.xhtml" media-type="application/xhtml+xml"/>
  <item id="pic" href="fig.jpg" media-type="image/jpeg"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="ix"/></spine></package>`,
			"O/fig.jpg": string(generateNoiseJPEG(t)),
			"O/ch1.xhtml": `<html><body>
<h2>Chapter 1: <strong>Core</strong></h2>
<p id="p12">Critical paragraph referenced from index.</p>
<p class="newsletter-body">Inline code <code>alpha
- beta</code> stays intact.</p>
<ol><li>First</li><li>Second</li></ol>
<table><thead><tr><th>Op</th><th>Expr</th></tr></thead><tbody><tr><td><p>Pipe</p><p>Op</p></td><td><code>a | b</code></td></tr></tbody></table>
<figure><img src="fig.jpg" alt="Diagram"/><figcaption>Figure 1: Architecture.</figcaption></figure>
<p>Real footnote<a epub:type="noteref" href="#fn1">1</a>.</p>
<aside id="fn1" epub:type="footnote"><p><a href="#r1">1</a> Verified note.</p></aside>
</body></html>`,
			"O/index.xhtml": `<html><body><h2>Index</h2><p>Core, <a href="ch1.xhtml#p12">12</a></p></body></html>`,
		})

		if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{}); err != nil {
			t.Fatal(err)
		}
		md := readTestFile(t, filepath.Join(workDir, "book.md"))
		for _, want := range []string{
			"## Chapter 1: **Core**",
			"Critical paragraph referenced from index.",
			"`alpha - beta`",
			"| Pipe Op | `a | b` |",
			"![Diagram](images/fig.jpg)",
			"Figure 1: Architecture.",
			"[^1]: Verified note.",
		} {
			if !strings.Contains(md, want) {
				t.Errorf("missing %q in:\n%s", want, md)
			}
		}
		if strings.Contains(md, "::: quote") {
			t.Errorf("newsletter-body should not become quote:\n%s", md)
		}
		if _, err := pack.Pack(workDir, outEPUB, pack.Options{}); err != nil {
			t.Fatal(err)
		}
		validateEPUB3(t, outEPUB)
	})

	t.Run("RTL Arabic full round-trip", func(t *testing.T) {
		dir := t.TempDir()
		inEPUB := filepath.Join(dir, "ar.epub")
		workDir := filepath.Join(dir, "work")
		outEPUB := filepath.Join(dir, "out.epub")

		writeTestZip(t, inEPUB, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
			"O/b.opf":                `<package version="3.0"><metadata><dc:title>كتاب تجريبي</dc:title><dc:language>ar</dc:language></metadata><manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine page-progression-direction="rtl"><itemref idref="c1"/></spine></package>`,
			"O/c1.xhtml":             `<html><body><h2>الفصل الأول</h2><p>مرحبا <em>بالعالم</em>.</p></body></html>`,
		})
		if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{}); err != nil {
			t.Fatal(err)
		}
		if _, err := pack.Pack(workDir, outEPUB, pack.Options{}); err != nil {
			t.Fatal(err)
		}
		files := validateEPUB3(t, outEPUB)
		if !strings.Contains(string(files["OEBPS/content.opf"]), `page-progression-direction="rtl"`) {
			t.Error("expected RTL spine attribute")
		}
		if !strings.Contains(string(files["OEBPS/text/ch001.xhtml"]), `dir="rtl"`) {
			t.Error("expected dir=rtl on XHTML")
		}
		if !strings.Contains(string(files["OEBPS/text/toc.xhtml"]), "الفهرس") {
			t.Error("expected Arabic TOC heading")
		}
	})

	t.Run("LTR override on Arabic round-trip", func(t *testing.T) {
		dir := t.TempDir()
		inEPUB := filepath.Join(dir, "ar_ltr.epub")
		work1 := filepath.Join(dir, "work1")
		packed := filepath.Join(dir, "packed.epub")
		work2 := filepath.Join(dir, "work2")

		writeTestZip(t, inEPUB, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
			"O/b.opf":                `<package version="3.0"><metadata><dc:title>Kitab</dc:title><dc:language>ar</dc:language></metadata><manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine page-progression-direction="ltr"><itemref idref="c1"/></spine></package>`,
			"O/c1.xhtml":             `<html><body><h2>One</h2><p>Left-to-right text.</p></body></html>`,
		})
		if _, err := unpack.Unpack(inEPUB, work1, unpack.Options{}); err != nil {
			t.Fatal(err)
		}
		if _, err := pack.Pack(work1, packed, pack.Options{}); err != nil {
			t.Fatal(err)
		}
		validateEPUB3(t, packed)
		if _, err := unpack.Unpack(packed, work2, unpack.Options{}); err != nil {
			t.Fatal(err)
		}
		md2 := readTestFile(t, filepath.Join(work2, "book.md"))
		if !strings.Contains(md2, "direction: ltr\n") {
			t.Errorf("direction: ltr lost across unpack -> pack -> unpack:\n%s", md2)
		}
	})

	t.Run("German multilingual messy book with non-manifest cover", func(t *testing.T) {
		dir := t.TempDir()
		inEPUB := filepath.Join(dir, "de.epub")
		workDir := filepath.Join(dir, "work")
		outEPUB := filepath.Join(dir, "out.epub")

		writeTestZip(t, inEPUB, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
			"O/b.opf": `<package><metadata><title>Roman</title><language>de-DE</language></metadata>
<manifest>
  <item id="s" href="s.css" media-type="text/css"/>
  <item id="tp" href="titlepage.xhtml" media-type="application/xhtml+xml"/>
  <item id="imp" href="impressum.xhtml" media-type="application/xhtml+xml"/>
  <item id="p1" href="p1.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>
  <item id="ep" href="ep.xhtml" media-type="application/xhtml+xml"/>
  <item id="img" href="cover.jpg" media-type="image/jpeg"/>
</manifest>
<spine><itemref idref="tp"/><itemref idref="imp"/><itemref idref="p1"/><itemref idref="c1"/><itemref idref="ep"/></spine></package>`,
			"O/s.css":           `.epi p { font-style: italic; margin: 1em 2em }`,
			"O/titlepage.xhtml": `<html><body><div><svg><image xlink:href="cover.jpg"/></svg></div></body></html>`,
			"O/impressum.xhtml": `<html><body><p>Impressum &amp; Copyright</p></body></html>`,
			"O/p1.xhtml":        `<html><body><h1 class="part">Teil I</h1></body></html>`,
			"O/c1.xhtml":        `<html><body><p style="font-size: x-large">Kapitel 1</p><div class="epi"><p>Motto</p></div><p>Text.</p></body></html>`,
			"O/ep.xhtml":        `<html><body><h2>Nachwort</h2><p>Ende.</p></body></html>`,
			"O/cover.jpg":       string(generateNoiseJPEG(t)),
		})

		if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{}); err != nil {
			t.Fatal(err)
		}
		md := readTestFile(t, filepath.Join(workDir, "book.md"))
		for _, want := range []string{"cover: images/cover.jpg\n", "# Teil I\n", "## Kapitel 1\n\n::: epigraph\n\nMotto\n\n:::\n", "# Nachwort\n"} {
			if !strings.Contains(md, want) {
				t.Errorf("missing %q in:\n%s", want, md)
			}
		}
		if strings.Contains(md, "Impressum") {
			t.Errorf("German impressum should be removed:\n%s", md)
		}
		if _, err := pack.Pack(workDir, outEPUB, pack.Options{}); err != nil {
			t.Fatal(err)
		}
		files := validateEPUB3(t, outEPUB)
		if !strings.Contains(string(files["OEBPS/text/toc.xhtml"]), "<h2>Inhalt</h2>") {
			t.Errorf("expected German TOC heading Inhalt:\n%s", files["OEBPS/text/toc.xhtml"])
		}
	})
}

func TestEndToEndNestedFootnotesAndNewFeaturesRoundTrip(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte(`---
title: Feature Round-Trip
language: en
---

## One

See [Example](https://example.com/a(b)) and [Mail](mailto:a@example.com), ~~struck~~ text[^1].

5. Fifth item
6. Sixth item
  - Nested bullet
  - Second nested

[^1]: Outer note referencing nested[^2].

[^2]: Inner nested note.
`), 0o644)

	ep1 := filepath.Join(dir, "ep1.epub")
	if _, err := pack.Pack(srcDir, ep1, pack.Options{}); err != nil {
		t.Fatal(err)
	}
	validateEPUB3(t, ep1)

	reWork := filepath.Join(dir, "rework")
	rep, err := unpack.Unpack(ep1, reWork, unpack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Footnotes != 2 {
		t.Fatalf("expected 2 footnotes on re-unpack, got %d", rep.Footnotes)
	}
	reMD := readTestFile(t, filepath.Join(reWork, "book.md"))
	for _, want := range []string{
		"[Example](https://example.com/a(b))",
		"[Mail](mailto:a@example.com)",
		"~~struck~~",
		"5. Fifth item\n6. Sixth item\n  - Nested bullet\n  - Second nested",
		"[^1]: Outer note referencing nested[^2].",
		"[^2]: Inner nested note.",
	} {
		if !strings.Contains(reMD, want) {
			t.Errorf("missing %q in re-unpacked book.md:\n%s", want, reMD)
		}
	}

	ep2 := filepath.Join(dir, "ep2.epub")
	if _, err := pack.Pack(reWork, ep2, pack.Options{}); err != nil {
		t.Fatal(err)
	}
	validateEPUB3(t, ep2)
}

func TestPartWithProseAndStandaloneH1RoundTrip(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte(`---
title: Parts Round-Trip
language: tr
---

# Kısım Bir

Alt bölümü olmayan ama gövde metni bulunan kısım.

# Kısım İki

## Birinci Bölüm

Bölüm metni.

# Yazarın Özel Notu

Son kısımdan sonra gelen bağımsız tekil bölüm.
`), 0o644)

	ep1 := filepath.Join(dir, "ep1.epub")
	if _, err := pack.Pack(srcDir, ep1, pack.Options{}); err != nil {
		t.Fatal(err)
	}
	validateEPUB3(t, ep1)

	reWork := filepath.Join(dir, "rework")
	if _, err := unpack.Unpack(ep1, reWork, unpack.Options{}); err != nil {
		t.Fatal(err)
	}
	reMD := readTestFile(t, filepath.Join(reWork, "book.md"))
	for _, want := range []string{
		"# Kısım Bir\n",
		"# Kısım İki\n",
		"## Birinci Bölüm\n",
		"# Yazarın Özel Notu\n",
	} {
		if !strings.Contains(reMD, want) {
			t.Errorf("missing %q in re-unpacked book.md:\n%s", want, reMD)
		}
	}
}
