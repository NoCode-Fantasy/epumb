// notes.go: Footnote link detection and footnote body extraction.
package unpack

import (
	"epubmd/internal/epub"
	"epubmd/internal/markdown"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var noteLinkTextRe = regexp.MustCompile(`^[\[(]?(\d{1,4}|\*{1,3}|†|‡)[\])]?$`)

// findNotes scans all spine HTML documents to pair footnote reference links (<a>)
// with their target footnote block containers.
func (u *unpacker) findNotes(docs map[string]*html.Node) {
	elementsByID := map[string]*html.Node{}
	for filePath, doc := range docs {
		each(doc, func(node *html.Node) {
			if id := attr(node, "id"); id != "" {
				elementsByID[filePath+"#"+id] = node
			}
		})
	}

	noteIDByNode := map[*html.Node]string{}

	for _, filePath := range u.book.Spine {
		doc := docs[filePath]
		if doc == nil {
			continue
		}

		each(doc, func(anchor *html.Node) {
			targetFile, targetBlock := u.resolveNoteTarget(anchor, filePath, elementsByID, noteIDByNode)
			if targetBlock == nil {
				return
			}

			noteID := noteIDByNode[targetBlock]
			if noteID == "" {
				// Skip overly long containers; likely a section/chapter anchor rather than a footnote.
				if len(textOf(targetBlock)) > 3000 {
					return
				}

				noteID = strconv.Itoa(len(u.noteList) + 1)
				noteIDByNode[targetBlock] = noteID
				u.noteBodies[targetBlock] = true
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

func (u *unpacker) isInsideNote(node *html.Node) bool {
	for cur := node; cur != nil; cur = cur.Parent {
		if u.noteBodies[cur] {
			return true
		}
	}
	return false
}

func hasAncestor(node, ancestor *html.Node) bool {
	for cur := node; cur != nil; cur = cur.Parent {
		if cur == ancestor {
			return true
		}
	}
	return false
}

// resolveNoteTarget checks whether anchor is a footnote reference and returns its enclosing target block.
func (u *unpacker) resolveNoteTarget(
	anchor *html.Node,
	filePath string,
	elementsByID map[string]*html.Node,
	noteIDByNode map[*html.Node]string,
) (string, *html.Node) {
	if anchor.Type != html.ElementNode || anchor.Data != "a" || u.isInsideNote(anchor) {
		return "", nil
	}

	href := attr(anchor, "href")
	if !strings.Contains(href, "#") {
		return "", nil
	}

	isExplicitNoteRef := slices.Contains(strings.Fields(attr(anchor, "epub:type")), "noteref")
	if !isExplicitNoteRef && !noteLinkTextRe.MatchString(textOf(anchor)) {
		return "", nil
	}

	targetFile, fragment := epub.Resolve(filePath, href)
	targetBlock := elementsByID[targetFile+"#"+fragment]

	// Walk up to the enclosing block-level element that holds the footnote text.
	for targetBlock != nil && !(targetBlock.Type == html.ElementNode && blockTags[targetBlock.Data]) {
		targetBlock = targetBlock.Parent
	}

	// Reject invalid targets: missing, <body>, headings, <hr>, elements nested inside another note, or self-links.
	if targetBlock == nil ||
		targetBlock.Data == "body" ||
		targetBlock.Data == "hr" ||
		headingLevel(targetBlock.Data) > 0 ||
		(u.isInsideNote(targetBlock) && noteIDByNode[targetBlock] == "") ||
		hasAncestor(anchor, targetBlock) {
		return "", nil
	}

	return targetFile, targetBlock
}

// leadingNoteMarkRe strips a back-link marker that survived as plain text ("1. ", "[1] ", "(2) ", "* ").
// A bare number without a delimiter is deliberately NOT matched: a note such as
// "1914 yılında ..." starts with real content. Markers wrapped in an element
// (<a>1</a>, <sup>1</sup>) are removed from the DOM by stripLeadingBacklink instead.
var leadingNoteMarkRe = regexp.MustCompile(
	`^(?:<sup>\\?\[?(?:\d{1,4}|(?:\\\*){1,3}|†|‡)[\]).]?</sup>` +
		`|\\?\[?(?:(?:\\\*){1,3}|†|‡)[\]).]?` +
		`|\\?\[?\d{1,4}[\]).])\s*`)

// stripLeadingBacklink removes the leading marker element (<a href="#ref">1</a>, <sup>1</sup>, ...)
// that most EPUB endnotes start with, so the number is not rendered into the note text.
func stripLeadingBacklink(note *html.Node) {
	var first *html.Node
	each(note, func(n *html.Node) {
		if first == nil && n.Type == html.TextNode && strings.TrimSpace(n.Data) != "" {
			first = n
		}
	})
	if first == nil {
		return
	}

	// Outermost wrapper (below the note itself) whose entire text is just the marker.
	var marker *html.Node
	for n := first.Parent; n != nil && n != note; n = n.Parent {
		isLink := n.Data == "a" && strings.Contains(attr(n, "href"), "#")
		isWrapper := n.Data == "sup" || n.Data == "span" || n.Data == "strong" || n.Data == "b"
		if (isLink || isWrapper) && noteLinkTextRe.MatchString(textOf(n)) {
			marker = n
		}
	}
	if marker != nil && marker.Parent != nil {
		marker.Parent.RemoveChild(marker)
	}
}

// noteText converts a footnote's HTML node into Markdown text (preserving multi-paragraph line breaks)
// and returns any image output paths referenced inside the footnote.
func (u *unpacker) noteText(filePath string, noteNode *html.Node) (string, []string) {
	// Temporarily unmark this node so the walker processes it instead of skipping it.
	delete(u.noteBodies, noteNode)
	defer func() { u.noteBodies[noteNode] = true }()

	stripLeadingBacklink(noteNode)

	w := &walker{unpacker: u, file: filePath}
	w.Block(noteNode, walkContext{})

	imgMap := map[string]bool{}
	collectBlockImages(w.blocks, imgMap)
	var imgs []string
	for img := range imgMap {
		imgs = append(imgs, img)
	}

	var parts []string
	for _, block := range w.blocks {
		if len(block.Runs) > 0 {
			parts = append(parts, strings.ReplaceAll(markdown.InlineMD(block.Runs), "\\\n", " "))
		}
	}

	text := strings.Join(parts, "\\\n  ")
	if text == "" {
		// Fallback for footnotes hidden via CSS (e.g., display: none).
		text = markdown.EscapeText(textOf(noteNode))
	}

	// Strip a leftover plain-text marker (e.g., "1. ", "[1] ").
	return leadingNoteMarkRe.ReplaceAllString(text, ""), imgs
}
