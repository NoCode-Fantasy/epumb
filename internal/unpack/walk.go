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
	style       Style
	wrap        string
	inset       bool
	orderedList bool
	ancestors   []Ancestor
}

func (c walkContext) pushAncestor(node *html.Node) walkContext {
	next := make([]Ancestor, len(c.ancestors)+1)
	copy(next, c.ancestors)
	next[len(c.ancestors)] = Ancestor{Tag: node.Data, Classes: strings.Fields(attr(node, "class"))}
	c.ancestors = next
	return c
}

type walker struct {
	unpacker *unpacker
	file     string
	sheet    *Sheet
	blocks   []markdown.Block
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

// paragraph finalizes collected inline runs into a Block (image, break, or text block).
func (w *walker) paragraph(runs []markdown.Run, ctx walkContext, kind markdown.BlockKind) {
	runs = markdown.Normalize(runs)
	if len(runs) == 0 {
		return
	}

	text := markdown.PlainText(runs)
	imageCount := 0
	for _, r := range runs {
		if r.Img != "" {
			imageCount++
		}
	}

	if imageCount > 0 && text == "" {
		for _, r := range runs {
			if r.Img != "" {
				w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindImage, Src: r.Img, Alt: r.Alt})
			}
		}
		return
	}

	if imageCount == 0 && isSceneBreak(text) {
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
		return
	}

	wrap := ctx.wrap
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
		Kind:    kind,
		Ordered: kind == markdown.KindListItem && ctx.orderedList,
		Wrap:    wrap,
		Runs:    runs,
		Size:    ctx.style.Size,
	})
}

// inline collects styled Runs from an inline HTML subtree.
func (w *walker) inline(node *html.Node, ctx walkContext, sup, sub bool, runs *[]markdown.Run) {
	if node.Type == html.TextNode {
		*runs = append(*runs, markdown.Run{
			Text: invisibleCharsReplacer.Replace(node.Data),
			I:    ctx.style.Italic && !ctx.style.Code,
			B:    ctx.style.Bold && !ctx.style.Code,
			U:    ctx.style.Underline && !ctx.style.Code,
			Code: ctx.style.Code,
			Sup:  sup && !ctx.style.Code,
			Sub:  sub && !ctx.style.Code,
		})
		return
	}
	if node.Type != html.ElementNode {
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
		if w.unpacker.opt.NoSmall && w.unpacker.isSmallImage(w.file, src) {
			return
		}
		if outName := w.unpacker.registerImage(w.file, src); outName != "" {
			alt := strings.Join(strings.Fields(attr(node, "alt")), " ")
			*runs = append(*runs, markdown.Run{Img: outName, Alt: alt})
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

func (w *walker) computeStyle(node *html.Node, ctx walkContext) (computed Style, action string, visible bool) {
	classes := strings.Fields(attr(node, "class"))
	computed = w.sheet.ComputeWithAncestors(ctx.style, ctx.ancestors, node.Data, classes, attr(node, "style"))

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
	return computed, action, action != "drop" && !computed.Hidden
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
	switch node.Data {
	case "ol":
		ctx.orderedList = true
	case "ul":
		ctx.orderedList = false
	}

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
	switch action {
	case "break":
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
	case markdown.WrapQuote, markdown.WrapEpigraph, markdown.WrapCenter, markdown.WrapRight:
		ctx.wrap = action
	case "plain":
		ctx.wrap, ctx.style.Align, ctx.inset = "", "", false
	case "h1", "h2", "h3":
		level = int(action[1] - '0')
	}

	childCtx := ctx.pushAncestor(node)

	switch {
	case node.Data == "hr":
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
		return
	case node.Data == "pre":
		w.walkPre(node, childCtx)
		return
	case level > 0:
		w.walkHeading(node, childCtx, level, classInfo, action)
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
		if isBlock(c) {
			w.paragraph(runs, childCtx, markdown.KindParagraph)
			runs = nil
			sawChildBlock = true
			w.Block(c, childCtx)
			continue
		}
		if c.Type == html.ElementNode && c.Data == "br" {
			sawLineBreak = true
		}
		w.inline(c, childCtx, false, false, &runs)
	}
	w.paragraph(runs, childCtx, markdown.KindParagraph)

	if len(w.blocks) == blocksBefore && !sawChildBlock && isEmptyBreakNode(node, sawLineBreak) {
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindBreak})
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
		w.blocks = append(w.blocks, markdown.Block{
			Kind: markdown.KindCode,
			Wrap: ctx.wrap,
			Runs: []markdown.Run{{Text: code, Code: true}},
		})
	}
}

func (w *walker) walkListItem(node *html.Node, ctx walkContext) {
	var itemRuns, inlineBuf []markdown.Run
	appendRuns := func(runs []markdown.Run) {
		if runs = markdown.Normalize(runs); len(runs) > 0 {
			if len(itemRuns) > 0 {
				itemRuns = append(itemRuns, markdown.Run{Text: "\n"})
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
		if !isBlock(c) {
			w.inline(c, ctx, false, false, &inlineBuf)
			continue
		}
		flushInline()
		sub := &walker{unpacker: w.unpacker, file: w.file, sheet: w.sheet}
		sub.Block(c, ctx)
		for _, b := range sub.blocks {
			switch b.Kind {
			case markdown.KindParagraph:
				appendRuns(b.Runs)
			case markdown.KindBreak:
			default:
				flushItem()
				w.blocks = append(w.blocks, b)
			}
		}
	}
	flushItem()
}

func (w *walker) walkHeading(node *html.Node, ctx walkContext, level int, classInfo, action string) {
	var runs []markdown.Run
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		w.inline(c, ctx, false, false, &runs)
	}
	var imgs []markdown.Block
	textRuns := runs[:0]
	for _, r := range runs {
		if r.Img != "" {
			imgs = append(imgs, markdown.Block{Kind: markdown.KindImage, Src: r.Img, Alt: r.Alt})
		} else {
			textRuns = append(textRuns, r)
		}
	}
	if title := markdown.PlainText(textRuns); title != "" {
		switch {
		case action == "h1" || strings.Contains(classInfo, "part") || strings.Contains(classInfo, "kisim"):
			level = -1 // part; sectionHeading turns -1 into "#"
		case action == "h2" || action == "h3":
			// level was already set from the action in Block
		case strings.Contains(classInfo, "chapter") || action != "":
			level = max(level, 2)
		}
		h := markdown.Block{Kind: markdown.KindHeading, Level: level, Runs: textRuns}
		retitle(&h, title)
		w.blocks = append(w.blocks, h)
	}
	w.blocks = append(w.blocks, imgs...)
}

func (w *walker) walkTable(tableNode *html.Node, ctx walkContext) {
	var rows [][][]markdown.Run
	hasHeader := false
	each(tableNode, func(rowNode *html.Node) {
		if rowNode.Type != html.ElementNode || rowNode.Data != "tr" {
			return
		}
		var cells [][]markdown.Run
		allTH := true
		for c := rowNode.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
				allTH = allTH && c.Data == "th"
				var runs []markdown.Run
				w.inline(c, ctx.pushAncestor(c), false, false, &runs)
				cells = append(cells, markdown.Normalize(runs))
			}
		}
		if len(cells) == 0 {
			return
		}
		if len(rows) == 0 {
			inTHead := rowNode.Parent != nil && rowNode.Parent.Type == html.ElementNode && rowNode.Parent.Data == "thead"
			hasHeader = allTH || inTHead
		}
		rows = append(rows, cells)
	})
	if len(rows) > 0 {
		w.blocks = append(w.blocks, markdown.Block{Kind: markdown.KindTable, Rows: rows, Header: hasHeader})
	}
}
