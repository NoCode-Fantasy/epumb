// walk.go: Walks an XHTML DOM tree and converts it into intermediate Blocks and Runs.
package unpack

import (
	"epubmd/internal/markdown"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

type walkContext struct {
	style Style
	wrap  string
	inset bool // true when inside a container with substantial left+right margins
}

type walker struct {
	unpacker *unpacker
	blocks   []markdown.Block
}

var (
	sceneBreakRe           = regexp.MustCompile(`^[\s*⁂⁑•·~◊♦❖✻✦—–\-#_=+o○●]+$`)
	invisibleCharsReplacer = strings.NewReplacer(
		"\u00ad", "", // soft hyphen
		"\u00a0", " ", // non-breaking space
		"\u200b", "", // zero-width space
	)
	tableCellReplacer = strings.NewReplacer("\\\n", " ", "|", "/")
)

// isSceneBreak reports whether short ornamental symbol text (excluding a lone "o") marks a scene break.
func isSceneBreak(text string) bool {
	if len(text) > 24 || !sceneBreakRe.MatchString(text) {
		return false
	}
	return strings.IndexFunc(text, func(r rune) bool { return r != 'o' && r != ' ' }) >= 0
}

func imageSrc(node *html.Node) string {
	for _, key := range []string{"src", "xlink:href", "href"} {
		if src := attr(node, key); src != "" {
			return src
		}
	}
	return ""
}

// paragraph finalizes collected inline runs into a Block (image, break, or text block).
func (w *walker) paragraph(runs []markdown.Run, ctx walkContext, kind markdown.BlockKind) {
	runs = markdown.Normalize(runs)
	if len(runs) == 0 {
		return
	}

	text := markdown.PlainText(runs)
	imageCount := 0
	for _, run := range runs {
		if run.Img != "" {
			imageCount++
		}
	}

	// A paragraph containing only images becomes standalone block-level image(s).
	if imageCount > 0 && text == "" {
		for _, run := range runs {
			if run.Img != "" {
				w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindImage, Src: run.Img})
			}
		}
		return
	}

	if imageCount == 0 && isSceneBreak(text) {
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
		return
	}

	wrap := ctx.wrap
	// Check alignment on the finalized paragraph rather than generic outer divs.
	if wrap == "" && ctx.inset && ctx.style.Align != "center" {
		wrap = markdown.WrapQuote
	}
	if wrap == "" {
		switch ctx.style.Align {
		case "center":
			wrap = markdown.WrapCenter
		case "right":
			wrap = markdown.WrapRight
		}
	}

	// Italicized inset quotes are promoted to epigraphs, stripping redundant italic runs.
	if wrap == markdown.WrapQuote && ctx.style.Italic {
		wrap = markdown.WrapEpigraph
	}
	if wrap == markdown.WrapEpigraph && ctx.style.Italic {
		for i := range runs {
			runs[i].I = false
		}
		runs = markdown.Normalize(runs)
	}

	w.blocks = append(w.blocks, markdown.Block{
		Kind: kind,
		Wrap: wrap,
		Runs: runs,
		Size: ctx.style.Size,
	})
}

// inline collects styled Runs from an inline HTML subtree.
func (w *walker) inline(node *html.Node, ctx walkContext, sup, sub bool, runs *[]markdown.Run) {
	switch node.Type {
	case html.TextNode:
		*runs = append(*runs, markdown.Run{
			Text: invisibleCharsReplacer.Replace(node.Data),
			I:    ctx.style.Italic,
			B:    ctx.style.Bold,
			U:    ctx.style.Underline,
			Sup:  sup,
			Sub:  sub,
		})
		return

	case html.ElementNode:
		// handled below

	default:
		return
	}

	if noteID := w.unpacker.noteRefs[node]; noteID != "" {
		*runs = append(*runs, markdown.Run{Note: noteID})
		return
	}

	switch node.Data {
	case "br":
		*runs = append(*runs, markdown.Run{Text: "\n"})
		return

	case "img", "image":
		src := imageSrc(node)
		if w.unpacker.opt.NoSmall && w.unpacker.isSmallImage(src) {
			return
		}
		if outName := w.unpacker.registerImage(src); outName != "" {
			*runs = append(*runs, markdown.Run{Img: outName})
		}
		return

	case "script", "style", "title":
		return

	case "sup":
		sup = true

	case "sub":
		sub = true
	}

	var visible bool
	ctx.style, _, visible = w.computeStyle(node, ctx)
	if !visible {
		return
	}

	for child := node.FirstChild; child != nil; child = child.NextSibling {
		w.inline(child, ctx, sup, sub, runs)
	}
}

// computeStyle calculates CSS style for node, checks -map overrides, and records unknown classes.
func (w *walker) computeStyle(node *html.Node, ctx walkContext) (computed Style, action string, visible bool) {
	classes := strings.Fields(attr(node, "class"))
	computed = w.unpacker.sheet.Compute(ctx.style, node.Data, classes, attr(node, "style"))

	for _, cls := range classes {
		if mapped := w.unpacker.opt.Map[cls]; mapped != "" {
			action = mapped
			continue
		}

		// Record classes missing from CSS on common elements so the user can inspect them.
		isCommonContainer := node.Data == "p" || node.Data == "div" || node.Data == "span"
		if !w.unpacker.sheet.classes[cls] && isCommonContainer {
			stat := w.unpacker.unknown[cls]
			if stat == nil {
				sampleRunes := []rune(textOf(node))
				sample := string(sampleRunes[:min(len(sampleRunes), 60)])
				stat = &classStat{sample: sample}
				w.unpacker.unknown[cls] = stat
			}
			stat.count++
		}
	}

	visible = action != "drop" && !computed.Hidden
	return computed, action, visible
}

// Block recursively converts a block-level HTML subtree into Blocks.
func (w *walker) Block(node *html.Node, ctx walkContext) {
	if w.unpacker.noteBodies[node] {
		return
	}

	style, action, visible := w.computeStyle(node, ctx)
	if !visible || (node.Data == "nav" && strings.Contains(attr(node, "epub:type"), "toc")) {
		return
	}

	ctx.style = style
	ctx.inset = ctx.inset || style.Inset

	classInfo := strings.ToLower(attr(node, "class") + " " + attr(node, "epub:type"))
	switch {
	case node.Data == "blockquote":
		ctx.wrap = markdown.WrapQuote
	case strings.Contains(classInfo, "epigraph"):
		ctx.wrap = markdown.WrapEpigraph
	case strings.Contains(classInfo, "quote") || strings.Contains(classInfo, "letter"):
		ctx.wrap = markdown.WrapQuote
	}

	level := headingLevel(node.Data)

	// Apply explicit -map class actions.
	switch action {
	case "break":
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
	case markdown.WrapQuote, markdown.WrapEpigraph, markdown.WrapCenter, markdown.WrapRight:
		ctx.wrap = action
	case "plain":
		ctx.wrap = ""
		ctx.style.Align = ""
		ctx.inset = false
	case "h1", "h2", "h3":
		level = int(action[1] - '0')
	}

	switch {
	case node.Data == "hr":
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
		return

	case level > 0:
		w.walkHeading(node, ctx, level, classInfo, action)
		return

	case node.Data == "table":
		w.walkTable(node, ctx)
		return
	}

	kind := markdown.KindParagraph
	if node.Data == "li" {
		kind = markdown.KindListItem
	}

	blocksBefore := len(w.blocks)
	var runs []markdown.Run
	sawChildBlock := false
	sawLineBreak := false

	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if isBlock(child) {
			w.paragraph(runs, ctx, kind)
			runs = nil
			sawChildBlock = true
			w.Block(child, ctx)
			continue
		}
		if child.Type == html.ElementNode && child.Data == "br" {
			sawLineBreak = true
		}
		w.inline(child, ctx, false, false, &runs)
	}

	w.paragraph(runs, ctx, kind)

	// An empty <p> or <br>-only element acts as a candidate scene break (trimmed at edges later).
	if len(w.blocks) == blocksBefore && !sawChildBlock && (node.Data == "p" || sawLineBreak) {
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
	}
}

func (w *walker) walkHeading(node *html.Node, ctx walkContext, level int, classInfo, action string) {
	var runs []markdown.Run
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		w.inline(child, ctx, false, false, &runs)
	}

	var imageBlocks []markdown.Block
	textRuns := runs[:0]
	for _, run := range runs {
		if run.Img != "" {
			imageBlocks = append(imageBlocks, markdown.Block{Kind: markdown.KindImage, Src: run.Img})
		} else {
			textRuns = append(textRuns, run)
		}
	}

	if title := markdown.PlainText(textRuns); title != "" {
		// Store provisional HTML heading level; sectionHeading() finalizes hierarchy later.
		if strings.Contains(classInfo, "part") || strings.Contains(classInfo, "kisim") {
			level = -1
		} else if strings.Contains(classInfo, "chapter") || action != "" {
			level = max(level, 2)
		}

		heading := markdown.Block{Kind: markdown.KindHeading, Level: level, Runs: textRuns}
		retitle(&heading, title)
		w.blocks = append(w.blocks, heading)
	}

	w.blocks = append(w.blocks, imageBlocks...)
}

func (w *walker) walkTable(tableNode *html.Node, ctx walkContext) {
	var rows [][]string

	each(tableNode, func(rowNode *html.Node) {
		if rowNode.Type != html.ElementNode || rowNode.Data != "tr" {
			return
		}
		var cells []string
		for cellNode := rowNode.FirstChild; cellNode != nil; cellNode = cellNode.NextSibling {
			if cellNode.Type == html.ElementNode && (cellNode.Data == "td" || cellNode.Data == "th") {
				var runs []markdown.Run
				w.inline(cellNode, ctx, false, false, &runs)
				cellMD := markdown.InlineMD(markdown.Normalize(runs))
				cells = append(cells, tableCellReplacer.Replace(cellMD))
			}
		}
		rows = append(rows, cells)
	})

	if len(rows) > 0 {
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindTable, Rows: rows})
	}
}
