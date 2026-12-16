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
	// Index every element with an "id" attribute across all spine documents
	elementsByID := map[string]*html.Node{}
	for filePath, doc := range docs {
		each(doc, func(node *html.Node) {
			if id := attr(node, "id"); id != "" {
				elementsByID[filePath+"#"+id] = node
			}
		})
	}

	isInsideNote := func(node *html.Node) bool {
		for cur := node; cur != nil; cur = cur.Parent {
			if u.noteBodies[cur] {
				return true
			}
		}
		return false
	}

	noteIDByNode := map[*html.Node]string{}

	for _, filePath := range u.book.Spine {
		doc := docs[filePath]
		if doc == nil {
			continue
		}

		each(doc, func(anchor *html.Node) {
			if anchor.Type != html.ElementNode || anchor.Data != "a" || isInsideNote(anchor) {
				return
			}

			href := attr(anchor, "href")
			if !strings.Contains(href, "#") {
				return
			}

			isExplicitNoteRef := slices.Contains(strings.Fields(attr(anchor, "epub:type")), "noteref")
			if !isExplicitNoteRef && !noteLinkTextRe.MatchString(textOf(anchor)) {
				return
			}

			targetFile, fragment := epub.Resolve(filePath, href)
			targetBlock := elementsByID[targetFile+"#"+fragment]

			// Walk up to the enclosing block-level element that holds the footnote text
			for targetBlock != nil && !(targetBlock.Type == html.ElementNode && blockTags[targetBlock.Data]) {
				targetBlock = targetBlock.Parent
			}

			//? Reject invalid targets: missing, <body>, headings, or elements nested inside a different note
			if targetBlock == nil ||
				targetBlock.Data == "body" ||
				(len(targetBlock.Data) == 2 && targetBlock.Data[0] == 'h') ||
				(isInsideNote(targetBlock) && noteIDByNode[targetBlock] == "") {
				return
			}

			//? Ignore self-links where the anchor is already inside its own target block
			for ancestor := anchor; ancestor != nil; ancestor = ancestor.Parent {
				if ancestor == targetBlock {
					return
				}
			}

			noteID := noteIDByNode[targetBlock]
			if noteID == "" {
				//? Skip overly long containers; likely a section/chapter anchor rather than a footnote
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

// noteText converts a footnote's HTML node into a single-line Markdown string.
func (u *unpacker) noteText(filePath string, noteNode *html.Node) string {
	u.currentFile = filePath

	// Temporarily unmark this node so the walker processes it instead of skipping it
	delete(u.noteBodies, noteNode)
	defer func() { u.noteBodies[noteNode] = true }()

	stripLeadingBacklink(noteNode)

	walker := &walker{unpacker: u}
	walker.Block(noteNode, walkContext{})

	var parts []string
	for _, block := range walker.blocks {
		if len(block.Runs) > 0 {
			parts = append(parts, strings.ReplaceAll(markdown.InlineMD(block.Runs), "\\\n", " "))
		}
	}

	text := strings.Join(parts, " ")
	if text == "" {
		// Fallback for footnotes hidden via CSS (e.g., display: none)
		text = markdown.EscapeText(textOf(noteNode))
	}

	// Strip a leftover plain-text marker (e.g., "1. ", "[1] ")
	return leadingNoteMarkRe.ReplaceAllString(text, "")
}
