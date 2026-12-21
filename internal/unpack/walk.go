// walk.go: Lightweight DOM helpers and DOM-to-Markdown Block/Run conversion.
package unpack

import (
	"epubmd/internal/markdown"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var (
	blockTags = map[string]bool{
		"address": true, "article": true, "aside": true, "blockquote": true, "body": true,
		"center": true, "dd": true, "div": true, "dl": true, "dt": true, "figcaption": true,
		"figure": true, "footer": true, "h1": true, "h2": true, "h3": true, "h4": true,
		"h5": true, "h6": true, "header": true, "hr": true, "li": true, "main": true,
		"nav": true, "ol": true, "p": true, "pre": true, "section": true, "table": true, "ul": true,
	}
	sceneBreakRe           = regexp.MustCompile(`^[\s*⁂⁑•·~◊♦❖✻✦—–\-#_=+o○●]+$`)
	invisibleCharsReplacer = strings.NewReplacer("\u00ad", "", "\u00a0", " ", "\u200b", "")
)

// unpackBlock pairs a markdown.Block with unpack-only metadata so markdown.Block stays free of magic values.
type unpackBlock struct {
	block    markdown.Block
	fontSize float64
	isPart   bool
}

func attr(node *html.Node, key string) string {
	for _, a := range node.Attr {
		k := a.Key
		if a.Namespace != "" {
			k = a.Namespace + ":" + k
		}
		if k == key {
			return a.Val
		}
	}
	return ""
}

func each(node *html.Node, fn func(*html.Node)) {
	fn(node)
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		each(c, fn)
	}
}

func findElement(root *html.Node, tag string) *html.Node {
	var found *html.Node
	each(root, func(n *html.Node) {
		if found == nil && n.Type == html.ElementNode && n.Data == tag {
			found = n
		}
	})
	return found
}

func textOf(node *html.Node) string {
	var b strings.Builder
	each(node, func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
	})
	return strings.Join(strings.Fields(b.String()), " ")
}

func isBlock(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	if blockTags[node.Data] {
		return true
	}
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if isBlock(c) {
			return true
		}
	}
	return false
}

func headingLevel(tag string) int {
	if len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6' {
		return int(tag[1] - '0')
	}
	return 0
}

type walkContext struct {
	style       style
	wrap        string
	inset       bool
	orderedList bool
	ancestors   []ancestor
}

func (c walkContext) pushAncestor(node *html.Node) walkContext {
	next := make([]ancestor, len(c.ancestors)+1)
	copy(next, c.ancestors)
	next[len(c.ancestors)] = ancestor{
		tag:     node.Data,
		id:      attr(node, "id"),
		classes: strings.Fields(attr(node, "class")),
	}
	c.ancestors = next
	return c
}

type walker struct {
	unpacker  *unpacker
	file      string
	sheet     *sheet
	blocks    []unpackBlock
	allowNote *html.Node // when extracting a footnote body, allow walking this specific node
	skipNode  *html.Node // skip a specific node (e.g. leading backlink marker) without mutating the DOM
}

func isSceneBreak(text string) bool {
	return len(text) <= 24 && sceneBreakRe.MatchString(text) &&
		strings.IndexFunc(text, func(r rune) bool { return r != 'o' && r != ' ' }) >= 0
}

func imageSrc(node *html.Node) string {
	for _, key := range []string{"src", "xlink:href", "href"} {
		if src := attr(node, key); src != "" {
			return src
		}
	}
	return ""
}

// paragraph finalizes collected inline runs into an unpackBlock (image, break, or text block).
func (w *walker) paragraph(runs []markdown.Run, ctx walkContext, kind markdown.BlockKind) {
	runs = markdown.Normalize(runs)
	if len(runs) == 0 {
		return
	}

	text := markdown.PlainText(runs)
	imageCount, noteCount := 0, 0
	for _, r := range runs {
		switch r.Kind {
		case markdown.RunImage:
			imageCount++
		case markdown.RunNote:
			noteCount++
		}
	}

	if imageCount > 0 && text == "" && noteCount == 0 {
		for _, r := range runs {
			if r.Kind == markdown.RunImage {
				w.blocks = append(w.blocks, unpackBlock{
					block: markdown.Block{Kind: markdown.KindImage, Src: r.Src, Alt: r.Alt},
				})
			}
		}
		return
	}

	if imageCount == 0 && noteCount == 0 && isSceneBreak(text) {
		w.blocks = append(w.blocks, unpackBlock{
			block: markdown.Block{Kind: markdown.KindBreak},
		})
		return
	}

	wrap := ctx.wrap
	if wrap == "" && ctx.inset && ctx.style.align != "center" {
		wrap = markdown.WrapQuote
	}
	if wrap == "" {
		switch ctx.style.align {
		case "center":
			wrap = markdown.WrapCenter
		case "right":
			if !w.unpacker.rtl {
				wrap = markdown.WrapRight
			}
		}
	}

	if wrap == markdown.WrapQuote && ctx.style.italic {
		wrap = markdown.WrapEpigraph
	}
	if wrap == markdown.WrapEpigraph && ctx.style.italic {
		for i := range runs {
			if runs[i].Kind == markdown.RunText {
				runs[i].Style &^= markdown.StyleItalic
			}
		}
		runs = markdown.Normalize(runs)
	}

	w.blocks = append(w.blocks, unpackBlock{
		block: markdown.Block{
			Kind:    kind,
			Ordered: kind == markdown.KindListItem && ctx.orderedList,
			Wrap:    wrap,
			Runs:    runs,
		},
		fontSize: ctx.style.size,
	})
}

// inline collects styled Runs from an inline HTML subtree.
func (w *walker) inline(node *html.Node, ctx walkContext, sup, sub bool, runs *[]markdown.Run) {
	if node == w.skipNode {
		return
	}
	if node.Type == html.TextNode {
		text := invisibleCharsReplacer.Replace(node.Data)
		if ctx.style.code {
			*runs = append(*runs, markdown.Run{Kind: markdown.RunCode, Text: text})
			return
		}
		var st markdown.Style
		if ctx.style.italic {
			st |= markdown.StyleItalic
		}
		if ctx.style.bold {
			st |= markdown.StyleBold
		}
		if ctx.style.underline {
			st |= markdown.StyleUnderline
		}
		if sup {
			st |= markdown.StyleSup
		}
		if sub {
			st |= markdown.StyleSub
		}
		*runs = append(*runs, markdown.Run{Kind: markdown.RunText, Style: st, Text: text})
		return
	}
	if node.Type != html.ElementNode {
		return
	}

	if noteID := w.unpacker.noteRefs[node]; noteID != "" {
		*runs = append(*runs, markdown.Run{Kind: markdown.RunNote, Note: noteID})
		return
	}

	switch node.Data {
	case "br":
		*runs = append(*runs, markdown.Run{Kind: markdown.RunBreak})
		return
	case "img", "image":
		src := imageSrc(node)
		if w.unpacker.opt.NoSmall && w.unpacker.isSmallImage(w.file, src) {
			return
		}
		if outName := w.unpacker.registerImage(w.file, src); outName != "" {
			alt := strings.Join(strings.Fields(attr(node, "alt")), " ")
			*runs = append(*runs, markdown.Run{Kind: markdown.RunImage, Src: outName, Alt: alt})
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
	ctx = ctx.pushAncestor(node)
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		w.inline(c, ctx, sup, sub, runs)
	}
}

func (w *walker) computeStyle(node *html.Node, ctx walkContext) (computed style, action string, visible bool) {
	classes := strings.Fields(attr(node, "class"))
	computed = w.sheet.computeWithAncestors(ctx.style, ctx.ancestors, node.Data, attr(node, "id"), classes, attr(node, "style"))

	for _, cls := range classes {
		if mapped := w.unpacker.opt.Map[cls]; mapped != "" {
			action = mapped
			continue
		}
		if !w.sheet.classes[cls] && (node.Data == "p" || node.Data == "div" || node.Data == "span") {
			stat := w.unpacker.unknown[cls]
			if stat == nil {
				r := []rune(textOf(node))
				stat = &classStat{sample: string(r[:min(len(r), 60)])}
				w.unpacker.unknown[cls] = stat
			}
			stat.count++
		}
	}
	return computed, action, action != "drop" && !computed.hidden
}

// block recursively converts a block-level HTML subtree into unpackBlocks.
func (w *walker) block(node *html.Node, ctx walkContext) {
	if node == w.skipNode || (w.unpacker.noteBodies[node] && node != w.allowNote) {
		return
	}
	st, action, visible := w.computeStyle(node, ctx)
	if !visible || (node.Data == "nav" && hasAttrToken(node, "epub:type", "toc")) {
		return
	}

	ctx.style = st
	ctx.inset = ctx.inset || st.inset
	switch node.Data {
	case "ol":
		ctx.orderedList = true
	case "ul":
		ctx.orderedList = false
	}

	classAttr := attr(node, "class")
	switch {
	case node.Data == "blockquote":
		ctx.wrap = markdown.WrapQuote
	case hasAttrToken(node, "epub:type", "epigraph") || hasClassToken(classAttr, "epigraph"):
		ctx.wrap = markdown.WrapEpigraph
	case hasClassToken(classAttr, "quote", "blockquote", "pullquote", "quotation", "letter"):
		ctx.wrap = markdown.WrapQuote
	}

	level := headingLevel(node.Data)
	switch action {
	case "break":
		w.blocks = append(w.blocks, unpackBlock{block: markdown.Block{Kind: markdown.KindBreak}})
	case markdown.WrapQuote, markdown.WrapEpigraph, markdown.WrapCenter, markdown.WrapRight:
		ctx.wrap = action
	case "plain":
		ctx.wrap, ctx.style.align, ctx.inset = "", "", false
	case "h1", "h2", "h3":
		level = int(action[1] - '0')
	}

	childCtx := ctx.pushAncestor(node)

	switch {
	case node.Data == "hr":
		w.blocks = append(w.blocks, unpackBlock{block: markdown.Block{Kind: markdown.KindBreak}})
		return
	case node.Data == "pre":
		w.walkPre(node, childCtx)
		return
	case level > 0:
		w.walkHeading(node, childCtx, level, action)
		return
	case node.Data == "table":
		w.walkTable(node, childCtx)
		return
	case node.Data == "li":
		w.walkListItem(node, childCtx)
		return
	}

	blocksBefore := len(w.blocks)
	var runs []markdown.Run
	sawChildBlock, sawLineBreak := false, false

	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if c == w.skipNode {
			continue
		}
		if isBlock(c) {
			w.paragraph(runs, childCtx, markdown.KindParagraph)
			runs = nil
			sawChildBlock = true
			w.block(c, childCtx)
			continue
		}
		if c.Type == html.ElementNode && c.Data == "br" {
			sawLineBreak = true
		}
		w.inline(c, childCtx, false, false, &runs)
	}
	w.paragraph(runs, childCtx, markdown.KindParagraph)

	if len(w.blocks) == blocksBefore && !sawChildBlock && isEmptyBreakNode(node, sawLineBreak) {
		w.blocks = append(w.blocks, unpackBlock{block: markdown.Block{Kind: markdown.KindBreak}})
	}
}

// isEmptyBreakNode returns true when an element that produced no content represents an intentional
// blank-line scene break (e.g. <p>&nbsp;</p>, <p><br/></p>, <p></p>), while ignoring anchor-only
// or hidden-element paragraphs such as <p><a id="p1"/></p>.
func isEmptyBreakNode(node *html.Node, sawLineBreak bool) bool {
	if sawLineBreak {
		return true
	}
	if node.Data != "p" {
		return false
	}
	hasElement, hasBreakOrNBSP := false, false
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		each(c, func(n *html.Node) {
			if n.Type == html.ElementNode {
				hasElement = true
				if n.Data == "br" {
					hasBreakOrNBSP = true
				}
			} else if n.Type == html.TextNode && strings.ContainsRune(n.Data, '\u00a0') {
				hasBreakOrNBSP = true
			}
		})
	}
	return hasBreakOrNBSP || !hasElement
}

func (w *walker) walkPre(node *html.Node, ctx walkContext) {
	var b strings.Builder
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n == w.skipNode {
			return
		}
		switch n.Type {
		case html.TextNode:
			b.WriteString(strings.ReplaceAll(strings.ReplaceAll(n.Data, "\r\n", "\n"), "\u00a0", " "))
		case html.ElementNode:
			if n.Data == "br" {
				b.WriteByte('\n')
				return
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				collect(c)
			}
		}
	}
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		collect(c)
	}
	code := strings.TrimRight(strings.TrimPrefix(b.String(), "\n"), " \t\n")
	if strings.TrimSpace(code) != "" {
		w.blocks = append(w.blocks, unpackBlock{
			block: markdown.Block{
				Kind: markdown.KindCode,
				Wrap: ctx.wrap,
				Code: code,
			},
		})
	}
}

func (w *walker) walkListItem(node *html.Node, ctx walkContext) {
	var itemRuns, inlineBuf []markdown.Run
	appendRuns := func(runs []markdown.Run) {
		if runs = markdown.Normalize(runs); len(runs) > 0 {
			if len(itemRuns) > 0 {
				itemRuns = append(itemRuns, markdown.Run{Kind: markdown.RunBreak})
			}
			itemRuns = append(itemRuns, runs...)
		}
	}
	flushInline := func() {
		if len(inlineBuf) > 0 {
			appendRuns(inlineBuf)
			inlineBuf = nil
		}
	}
	flushItem := func() {
		flushInline()
		if len(itemRuns) > 0 {
			w.paragraph(itemRuns, ctx, markdown.KindListItem)
			itemRuns = nil
		}
	}

	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if c == w.skipNode {
			continue
		}
		if !isBlock(c) {
			w.inline(c, ctx, false, false, &inlineBuf)
			continue
		}
		flushInline()
		sub := &walker{
			unpacker:  w.unpacker,
			file:      w.file,
			sheet:     w.sheet,
			allowNote: w.allowNote,
			skipNode:  w.skipNode,
		}
		sub.block(c, ctx)
		for _, ub := range sub.blocks {
			switch ub.block.Kind {
			case markdown.KindParagraph:
				appendRuns(ub.block.Runs)
			case markdown.KindBreak:
			default:
				flushItem()
				w.blocks = append(w.blocks, ub)
			}
		}
	}
	flushItem()
}

func (w *walker) walkHeading(node *html.Node, ctx walkContext, level int, action string) {
	// Reset heading-level bold/italic so CSS defaults on <h1>-<h6> do not wrap plain headings
	// in **...** or _..._, while preserving inline child formatting (<em>, <strong>, <code>, etc.).
	headingCtx := ctx
	headingCtx.style.bold = false
	headingCtx.style.italic = false

	var runs []markdown.Run
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		w.inline(c, headingCtx, false, false, &runs)
	}
	var imgs []unpackBlock
	textRuns := runs[:0]
	for _, r := range runs {
		if r.Kind == markdown.RunImage {
			imgs = append(imgs, unpackBlock{block: markdown.Block{Kind: markdown.KindImage, Src: r.Src, Alt: r.Alt}})
		} else {
			textRuns = append(textRuns, r)
		}
	}
	textRuns = markdown.Normalize(textRuns)
	if markdown.PlainText(textRuns) != "" {
		classAttr := attr(node, "class")
		isPart := false
		switch {
		case action == "h1" || hasAttrToken(node, "epub:type", "part") || hasClassToken(classAttr, "part", "kisim"):
			isPart = true
		case action == "h2" || action == "h3":
			// level was already set from the action in block
		case hasAttrToken(node, "epub:type", "chapter") || hasClassToken(classAttr, "chapter") || action != "":
			level = max(level, 2)
		}
		w.blocks = append(w.blocks, unpackBlock{
			block:    markdown.Block{Kind: markdown.KindHeading, Level: level, Runs: textRuns},
			fontSize: ctx.style.size,
			isPart:   isPart,
		})
	}
	w.blocks = append(w.blocks, imgs...)
}

// collectTableRows returns only <tr> elements belonging directly to tableNode (skipping nested tables).
func collectTableRows(tableNode *html.Node) []*html.Node {
	var rows []*html.Node
	for c := tableNode.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		switch c.Data {
		case "tr":
			rows = append(rows, c)
		case "thead", "tbody", "tfoot":
			for r := c.FirstChild; r != nil; r = r.NextSibling {
				if r.Type == html.ElementNode && r.Data == "tr" {
					rows = append(rows, r)
				}
			}
		}
	}
	return rows
}

func (w *walker) collectCellRuns(node *html.Node, ctx walkContext, sup, sub bool, runs *[]markdown.Run) {
	if node == w.skipNode {
		return
	}
	firstBlock := true
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if c == w.skipNode {
			continue
		}
		if c.Type == html.ElementNode && blockTags[c.Data] {
			if !firstBlock || len(*runs) > 0 {
				*runs = append(*runs, markdown.Run{Kind: markdown.RunText, Text: " "})
			}
			firstBlock = false
			st, _, visible := w.computeStyle(c, ctx)
			if !visible {
				continue
			}
			childCtx := ctx.pushAncestor(c)
			childCtx.style = st
			w.collectCellRuns(c, childCtx, sup, sub, runs)
			continue
		}
		w.inline(c, ctx, sup, sub, runs)
	}
}

func (w *walker) walkTable(tableNode *html.Node, ctx walkContext) {
	var rows [][][]markdown.Run
	hasHeader := false
	for _, rowNode := range collectTableRows(tableNode) {
		if _, _, rowVisible := w.computeStyle(rowNode, ctx); !rowVisible {
			continue
		}
		var cells [][]markdown.Run
		allTH := true
		for c := rowNode.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
				st, _, cellVisible := w.computeStyle(c, ctx)
				if !cellVisible {
					continue
				}
				allTH = allTH && c.Data == "th"
				cellCtx := ctx.pushAncestor(c)
				cellCtx.style = st
				var runs []markdown.Run
				w.collectCellRuns(c, cellCtx, false, false, &runs)
				cells = append(cells, markdown.Normalize(runs))
			}
		}
		if len(cells) == 0 {
			continue
		}
		if len(rows) == 0 {
			inTHead := rowNode.Parent != nil && rowNode.Parent.Type == html.ElementNode && rowNode.Parent.Data == "thead"
			hasHeader = allTH || inTHead
		}
		rows = append(rows, cells)
	}
	if len(rows) > 0 {
		w.blocks = append(w.blocks, unpackBlock{
			block: markdown.Block{Kind: markdown.KindTable, Rows: rows, Header: hasHeader},
		})
	}
}
