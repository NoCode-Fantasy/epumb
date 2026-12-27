// notes.go: Footnote link detection and side-effect-free footnote body extraction.
package unpack

import (
	"epumb/internal/epub"
	"epumb/internal/markdown"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// ============================================================================
// Footnote Detection
// ============================================================================

var (
	noteLinkTextRe = regexp.MustCompile(`^[\[(]?(\d{1,4}|\*{1,3}|†|‡)[\])]?$`)
	backlinkMarkRe = regexp.MustCompile(`^[\[(]?[←↑↩^«]?(\d{1,4}|\*{1,3}|†|‡)[←↑↩^«]?[\]).]?$`)
)

type extractedNote struct {
	id     string
	text   string
	images []string
}

type noteContext struct {
	elementsByID map[string]*html.Node
	docOrder     map[*html.Node]int
	spineIndex   map[string]int
	noteIDByNode map[*html.Node]string
}

// findNotes scans all spine HTML documents to pair footnote reference links (<a>)
// with their target footnote block containers.
func (u *unpacker) findNotes(docs map[string]*html.Node) {
	ctx := noteContext{
		elementsByID: map[string]*html.Node{},
		docOrder:     map[*html.Node]int{},
		spineIndex:   make(map[string]int, len(u.book.Spine)),
		noteIDByNode: map[*html.Node]string{},
	}
	for idx, filePath := range u.book.Spine {
		if _, seen := ctx.spineIndex[filePath]; seen {
			continue
		}
		ctx.spineIndex[filePath] = idx
		doc := docs[filePath]
		if doc == nil {
			continue
		}
		order := 0
		each(doc, func(node *html.Node) {
			order++
			ctx.docOrder[node] = order
			if id := attr(node, "id"); id != "" {
				ctx.elementsByID[filePath+"#"+id] = node
			}
		})
	}

	seenFiles := map[string]bool{}
	for _, filePath := range u.book.Spine {
		if seenFiles[filePath] {
			continue
		}
		seenFiles[filePath] = true
		doc := docs[filePath]
		if doc == nil {
			continue
		}

		each(doc, func(anchor *html.Node) {
			targetFile, targetBlock, markerBlock := u.resolveNoteTarget(anchor, filePath, &ctx)
			if targetBlock == nil {
				return
			}

			noteID := ctx.noteIDByNode[targetBlock]
			if noteID == "" {
				// Skip overly long containers; likely a section/chapter anchor rather than a footnote.
				if utf8.RuneCountInString(textOf(targetBlock)) > 3000 {
					return
				}

				noteID = strconv.Itoa(len(u.noteList) + 1)
				ctx.noteIDByNode[targetBlock] = noteID
				u.noteBodies[targetBlock] = true
				if markerBlock != nil {
					ctx.noteIDByNode[markerBlock] = noteID
					u.noteBodies[markerBlock] = true
				}
				u.noteList = append(u.noteList, footnoteItem{
					file: targetFile,
					node: targetBlock,
					id:   noteID,
				})
			}

			u.noteRefs[anchor] = noteID
		})
	}
}

// ============================================================================
// Note Target Heuristics
// ============================================================================

func (u *unpacker) enclosingNote(node *html.Node) *html.Node {
	for cur := node; cur != nil; cur = cur.Parent {
		if u.noteBodies[cur] {
			return cur
		}
	}
	return nil
}

func (u *unpacker) isInsideNote(node *html.Node) bool {
	return u.enclosingNote(node) != nil
}

func hasAncestor(node, ancestor *html.Node) bool {
	for cur := node; cur != nil; cur = cur.Parent {
		if cur == ancestor {
			return true
		}
	}
	return false
}

func isInIndexContext(anchor *html.Node, filePath string) bool {
	if hasClassToken(attr(anchor, "class"), "noteref") {
		return false
	}
	base := path.Base(filePath)
	if hasClassToken(base, indexClassTokens...) && !(hasClassToken(base, "index") && hasClassToken(base, "split")) {
		return true
	}
	for cur := anchor; cur != nil; cur = cur.Parent {
		if cur.Type != html.ElementNode {
			continue
		}
		if hasAttrToken(cur, "epub:type", "index") ||
			hasAttrToken(cur, "role", "doc-index") ||
			hasClassToken(attr(cur, "class"), indexClassTokens...) {
			return true
		}
	}
	return false
}

// hasPrecedingTextInBlock reports whether targetElem has non-whitespace text before it inside targetBlock.
// Mid-paragraph inline anchors like <p>Alpha <a id="p12"/>beta</p> are cross-references, not footnote starts.
func hasPrecedingTextInBlock(targetBlock, targetElem *html.Node) bool {
	foundText := false
	reached := false
	var scan func(*html.Node)
	scan = func(n *html.Node) {
		if reached || foundText {
			return
		}
		if n == targetElem {
			reached = true
			return
		}
		if n.Type == html.TextNode && strings.TrimSpace(n.Data) != "" {
			foundText = true
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			scan(c)
		}
	}
	scan(targetBlock)
	return foundText
}

func isExplicitNoteContainer(targetBlock *html.Node) bool {
	for cur := targetBlock; cur != nil; cur = cur.Parent {
		if cur.Type != html.ElementNode {
			continue
		}
		if cur.Data == "body" {
			break
		}
		if cur.Data == "aside" ||
			hasAttrToken(cur, "epub:type", "footnote", "endnote", "rearnote", "note", "footnotes", "endnotes", "rearnotes", "notes") ||
			hasAttrToken(cur, "role", "doc-footnote", "doc-endnote", "doc-endnotes", "doc-rearnote") {
			return true
		}
	}
	return false
}

func blockHasNoteToken(targetBlock *html.Node, targetFile, fragment string) bool {
	if hasClassToken(fragment, noteClassTokens...) || hasClassToken(path.Base(targetFile), noteClassTokens...) {
		return true
	}
	for cur := targetBlock; cur != nil; cur = cur.Parent {
		if cur.Type != html.ElementNode {
			continue
		}
		if cur.Data == "body" {
			break
		}
		if hasClassToken(attr(cur, "id")+" "+attr(cur, "class"), noteClassTokens...) {
			return true
		}
	}
	return false
}

func isBacklinkText(s string) bool {
	s = strings.TrimSpace(s)
	if backlinkMarkRe.MatchString(s) {
		return true
	}
	if len(s) >= 2 && ((s[0] == '[' && s[len(s)-1] == ']') || (s[0] == '(' && s[len(s)-1] == ')')) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	lower := strings.ToLower(s)
	switch lower {
	case "↑", "↩", "^", "«", "←", "back":
		return true
	}
	return false
}

func isMarkerOnlyNoteBlock(n *html.Node) bool {
	hasMedia := false
	each(n, func(c *html.Node) {
		if c.Type == html.ElementNode && (c.Data == "img" || c.Data == "table" || c.Data == "pre" || c.Data == "svg") {
			hasMedia = true
		}
	})
	if hasMedia {
		return false
	}
	txt := strings.TrimSpace(textOf(n))
	return txt == "" || isBacklinkText(txt)
}

func nextElementSibling(n *html.Node) *html.Node {
	for cur := n.NextSibling; cur != nil; cur = cur.NextSibling {
		switch cur.Type {
		case html.ElementNode:
			return cur
		case html.TextNode:
			if strings.TrimSpace(cur.Data) != "" {
				return nil
			}
		}
	}
	return nil
}

func blockHasBacklinkTo(targetBlock, anchor *html.Node, targetFile, sourceFile string, elementsByID map[string]*html.Node) bool {
	anchorBlock := anchor
	for anchorBlock != nil && !(anchorBlock.Type == html.ElementNode && blockTags[anchorBlock.Data]) {
		anchorBlock = anchorBlock.Parent
	}
	if anchorBlock != nil && anchorBlock.Data == "body" {
		anchorBlock = nil
	}

	found := false
	each(targetBlock, func(n *html.Node) {
		if found || n.Type != html.ElementNode || n.Data != "a" {
			return
		}
		href := attr(n, "href")
		if !strings.Contains(href, "#") || strings.Contains(href, "://") || strings.HasPrefix(strings.ToLower(href), "mailto:") {
			return
		}
		backFile, backFrag := epub.Resolve(targetFile, href)
		if backFile != sourceFile {
			return
		}
		if backFrag != "" {
			if backTarget := elementsByID[backFile+"#"+backFrag]; backTarget != nil {
				if hasAncestor(backTarget, targetBlock) {
					return
				}
				if hasAncestor(anchor, backTarget) || (anchorBlock != nil && hasAncestor(backTarget, anchorBlock)) {
					found = true
					return
				}
			}
		}
		if targetFile != sourceFile && (backFrag == "" || isBacklinkText(textOf(n))) {
			found = true
		}
	})
	return found
}

// resolveNoteTarget checks whether anchor is a footnote reference and returns its enclosing target block
// (plus an optional marker-only sibling block to suppress when prose lives in the next sibling block).
func (u *unpacker) resolveNoteTarget(anchor *html.Node, filePath string, ctx *noteContext) (string, *html.Node, *html.Node) {
	if anchor.Type != html.ElementNode || anchor.Data != "a" {
		return "", nil, nil
	}

	href := attr(anchor, "href")
	if !strings.Contains(href, "#") || strings.Contains(href, "://") || strings.HasPrefix(strings.ToLower(href), "mailto:") {
		return "", nil, nil
	}

	isExplicitNoteRef := hasAttrToken(anchor, "epub:type", "noteref") || hasAttrToken(anchor, "role", "doc-noteref")
	if enc := u.enclosingNote(anchor); enc != nil {
		if bl := findLeadingBacklink(enc); bl != nil && hasAncestor(anchor, bl) {
			return "", nil, nil
		}
	} else if !isExplicitNoteRef && isExplicitNoteContainer(anchor) {
		for cur := anchor.Parent; cur != nil && cur.Data != "body"; cur = cur.Parent {
			if cur.Type == html.ElementNode && blockTags[cur.Data] && isExplicitNoteContainer(cur) {
				if bl := findLeadingBacklink(cur); bl != nil && hasAncestor(anchor, bl) {
					return "", nil, nil
				}
				break
			}
		}
	}

	if !isExplicitNoteRef {
		if !noteLinkTextRe.MatchString(textOf(anchor)) {
			return "", nil, nil
		}
		if isInIndexContext(anchor, filePath) {
			return "", nil, nil
		}
	}

	targetFile, fragment := epub.Resolve(filePath, href)
	targetElem := ctx.elementsByID[targetFile+"#"+fragment]
	if targetElem == nil {
		return "", nil, nil
	}
	if hasAttrToken(targetElem, "epub:type", "pagebreak") || hasAttrToken(targetElem, "role", "doc-pagebreak") {
		return "", nil, nil
	}

	// Walk up to the enclosing block-level element that holds the footnote text.
	targetBlock := targetElem
	for targetBlock != nil && !(targetBlock.Type == html.ElementNode && blockTags[targetBlock.Data]) {
		targetBlock = targetBlock.Parent
	}

	// Reject invalid targets: missing, <body>, headings, <hr>, elements nested inside another note, or self-links.
	if targetBlock == nil ||
		targetBlock.Data == "body" ||
		targetBlock.Data == "hr" ||
		headingLevel(targetBlock.Data) > 0 ||
		(u.isInsideNote(targetBlock) && ctx.noteIDByNode[targetBlock] == "") ||
		hasAncestor(anchor, targetBlock) {
		return "", nil, nil
	}

	if targetElem != targetBlock && hasPrecedingTextInBlock(targetBlock, targetElem) {
		return "", nil, nil
	}

	if !isExplicitNoteRef && !isExplicitNoteContainer(targetBlock) {
		if u.isInsideNote(anchor) {
			if !blockHasNoteToken(targetBlock, targetFile, fragment) {
				return "", nil, nil
			}
		}
		if ctx.spineIndex[targetFile] < ctx.spineIndex[filePath] {
			return "", nil, nil
		}
		switch {
		case blockHasBacklinkTo(targetBlock, anchor, targetFile, filePath, ctx.elementsByID):
			// Explicit backlink to source file confirms this block is a footnote.
		case blockHasNoteToken(targetBlock, targetFile, fragment):
			if targetFile == filePath && ctx.docOrder[targetBlock] <= ctx.docOrder[anchor] {
				return "", nil, nil
			}
		default:
			return "", nil, nil
		}
	}

	if isMarkerOnlyNoteBlock(targetBlock) {
		next := nextElementSibling(targetBlock)
		if next == nil ||
			!blockTags[next.Data] ||
			next.Data == "body" ||
			next.Data == "hr" ||
			headingLevel(next.Data) > 0 ||
			isMarkerOnlyNoteBlock(next) ||
			hasAncestor(anchor, next) ||
			(u.isInsideNote(next) && ctx.noteIDByNode[next] == "") {
			return "", nil, nil
		}
		return targetFile, next, targetBlock
	}

	return targetFile, targetBlock, nil
}

// ============================================================================
// Footnote Body Extraction
// ============================================================================

// leadingNoteMarkRe strips an unambiguous plain-text back-link marker ("[1] ", "(2) ", "2) ", "* ",
// "<sup>1</sup> "). Bare "N. " (e.g. "2. Dünya Savaşı", "1914. ...") is intentionally NOT matched
// because ordinal numbers and years start real note prose.
var (
	leadingNoteMarkRe = regexp.MustCompile(
		`^(?:<sup>\\?[\[(]?(?:\d{1,4}|(?:\\\*){1,3}|†|‡)[\]).]?</sup>` +
			`|\\?[\[(]?(?:(?:\\\*){1,3}|†|‡)[\]).]?` +
			`|(?:\\?\[|\()\d{1,4}[\])]\.?` +
			`|\d{1,4}\))\s*`)
	trailingBacklinkPunctRe = regexp.MustCompile(`^[\]).:]\s+`)
)

// findLeadingBacklink finds the leading marker element (<a href="#ref">1</a>, <sup>1</sup>, ...)
// that most EPUB endnotes start with, without mutating the DOM.
func findLeadingBacklink(note *html.Node) *html.Node {
	var first *html.Node
	each(note, func(n *html.Node) {
		if first == nil && n.Type == html.TextNode && strings.TrimSpace(n.Data) != "" {
			first = n
		}
	})
	if first == nil {
		return nil
	}

	// Outermost wrapper (below the note itself) whose entire text is just the marker.
	var marker *html.Node
	for n := first.Parent; n != nil && n != note; n = n.Parent {
		isLink := n.Data == "a" && strings.Contains(attr(n, "href"), "#")
		isWrapper := n.Data == "sup" || n.Data == "span" || n.Data == "strong" || n.Data == "b" || n.Data == "dt"
		if (isLink && isBacklinkText(textOf(n))) || (isWrapper && backlinkMarkRe.MatchString(strings.TrimSpace(textOf(n)))) {
			marker = n
		}
	}
	return marker
}

// extractNotes converts all detected footnote nodes into pure extractedNote values
// without mutating the parsed HTML DOM or toggling u.noteBodies.
func (u *unpacker) extractNotes() []extractedNote {
	out := make([]extractedNote, 0, len(u.noteList))
	for _, item := range u.noteList {
		text, imgs := u.noteText(item.file, item.node)
		out = append(out, extractedNote{id: item.id, text: text, images: imgs})
	}
	return out
}

// noteText converts a footnote's HTML node into Markdown text (preserving multi-paragraph line breaks,
// images, code, and tables) and returns any image output paths referenced inside the footnote.
func (u *unpacker) noteText(filePath string, noteNode *html.Node) (string, []string) {
	backlink := findLeadingBacklink(noteNode)

	w := &walker{
		unpacker:  u,
		file:      filePath,
		sheet:     u.sheetFor(filePath),
		allowNote: noteNode,
		skipNode:  backlink,
	}
	w.block(noteNode, walkContext{style: style{size: 1}})

	blocks := make([]markdown.Block, len(w.blocks))
	for i, ub := range w.blocks {
		blocks[i] = ub.block
	}

	imgMap := map[string]bool{}
	collectBlockImages(blocks, imgMap)
	imgs := make([]string, 0, len(imgMap))
	for img := range imgMap {
		imgs = append(imgs, img)
	}

	var parts []string
	for _, block := range blocks {
		switch block.Kind {
		case markdown.KindImage:
			parts = append(parts, markdown.InlineMD([]markdown.Run{{Kind: markdown.RunImage, Src: block.Src, Alt: block.Alt}}))
		case markdown.KindCode:
			if block.Code != "" {
				lines := strings.Split(block.Code, "\n")
				runs := make([]markdown.Run, 0, len(lines)*2)
				for i, line := range lines {
					if i > 0 {
						runs = append(runs, markdown.Run{Kind: markdown.RunBreak})
					}
					if line != "" {
						runs = append(runs, markdown.Run{Kind: markdown.RunCode, Text: line})
					}
				}
				parts = append(parts, strings.ReplaceAll(markdown.InlineMD(runs), "\\\n", "\\\n  "))
			}
		case markdown.KindTable:
			for _, row := range block.Rows {
				cells := make([]string, len(row))
				for i, cell := range row {
					cells[i] = strings.ReplaceAll(markdown.InlineMD(cell), "\\\n", " ")
				}
				parts = append(parts, strings.Join(cells, " | "))
			}
		default:
			if len(block.Runs) > 0 {
				parts = append(parts, strings.ReplaceAll(markdown.InlineMD(block.Runs), "\\\n", "\\\n  "))
			}
		}
	}

	text := strings.Join(parts, "\\\n  ")
	if text == "" {
		// Fallback for footnotes hidden via CSS (e.g., display: none).
		text = markdown.EscapeText(textOf(noteNode))
	}

	if backlink != nil {
		// Strip only a leftover separator right after a skipped backlink (e.g. "<a href='#r'>1</a>. Text").
		return trailingBacklinkPunctRe.ReplaceAllString(text, ""), imgs
	}
	// Strip a leftover unambiguous plain-text marker (e.g., "[1] ", "(1) ", "1) ").
	return leadingNoteMarkRe.ReplaceAllString(text, ""), imgs
}
