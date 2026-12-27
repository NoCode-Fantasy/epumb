// walk.go: Lightweight DOM helpers and DOM-to-Markdown Block/Run conversion.
package unpack

import (
	"epumb/internal/markdown"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// ============================================================================
// DOM Helpers
// ============================================================================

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
	block     markdown.Block
	fontSize  float64
	indent    float64
	topMargin float64
	noIndent  bool
	isPart    bool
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

// isBlock reports whether node is a block-level element or contains one (so inline wrappers split cleanly).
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

// ============================================================================
// Walker & Paragraph Finalization
// ============================================================================

type walkContext struct {
	style       style
	wrap        string
	inset       bool
	orderedList bool
	listDepth   int
	listStart   *int
}

type walker struct {
	unpacker     *unpacker
	file         string
	sheet        *sheet
	unknown      map[string]*classStat // per-page buffer merged into unpacker.unknown only for kept pages
	blocks       []unpackBlock
	ancestors    []ancestor // push/pop stack used only when sheet has descendant/child rules
	allowNote    *html.Node // when extracting a footnote body, allow walking this specific node
	skipNode     *html.Node // skip a specific node (e.g. leading backlink marker) without mutating the DOM
	skippedNotes bool       // true when a note body was skipped in the main body flow
}

func (w *walker) pushAncestor(tag, id string, classes []string) bool {
	if len(w.sheet.descRules) == 0 {
		return false
	}
	w.ancestors = append(w.ancestors, ancestor{tag: tag, id: id, classes: classes})
	return true
}

// isSceneBreak reports whether text consists solely of ornament characters (excluding plain "ooo" words).
func isSceneBreak(text string) bool {
	return utf8.RuneCountInString(text) <= 24 && sceneBreakRe.MatchString(text) &&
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

func resolveWrap(ctx walkContext, rtl bool) string {
	wrap := ctx.wrap
	if wrap == "" && ctx.inset && ctx.style.align != "center" {
		wrap = markdown.WrapQuote
	}
	if wrap == "" {
		switch ctx.style.align {
		case "center":
			wrap = markdown.WrapCenter
		case "right":
			if !rtl {
				wrap = markdown.WrapRight
			}
		}
	}
	if wrap == markdown.WrapQuote && ctx.style.italic {
		return markdown.WrapEpigraph
	}
	return wrap
}

// inlineContext clears inherited block italic on epigraphs so CSS defaults do not wrap
// plain epigraph text in _..._, while preserving explicit inline <em>/<i> children.
func (w *walker) inlineContext(ctx walkContext) walkContext {
	if resolveWrap(ctx, w.unpacker.rtl) == markdown.WrapEpigraph {
		ctx.style.italic = false
	}
	return ctx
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

	wrap := resolveWrap(ctx, w.unpacker.rtl)

	var listStart, listDepth int
	if kind == markdown.KindListItem {
		listDepth = max(ctx.listDepth-1, 0)
		if ctx.orderedList && ctx.listStart != nil && *ctx.listStart > 1 {
			listStart = *ctx.listStart
			*ctx.listStart = 0
		}
	}

	w.blocks = append(w.blocks, unpackBlock{
		block: markdown.Block{
			Kind:      kind,
			Ordered:   kind == markdown.KindListItem && ctx.orderedList,
			ListStart: listStart,
			ListDepth: listDepth,
			Wrap:      wrap,
			Runs:      runs,
		},
		fontSize:  ctx.style.size,
		indent:    ctx.style.indent,
		topMargin: ctx.style.topMargin,
		noIndent:  ctx.style.noIndent,
	})
}

// ============================================================================
// Inline & Block Traversal
// ============================================================================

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
		if ctx.style.strike {
			st |= markdown.StyleStrike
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
	case "math":
		w.unpacker.warnOnce("mathml:"+w.file, "MathML formula simplified to text (unsupported): "+path.Base(w.file))
	case "msup", "msub":
		isSup := node.Data == "msup"
		elemIdx := 0
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			childSup, childSub := sup, sub
			if c.Type == html.ElementNode {
				elemIdx++
				if elemIdx == 2 {
					if isSup {
						childSup = true
					} else {
						childSub = true
					}
				}
			}
			w.inline(c, ctx, childSup, childSub, runs)
		}
		return
	case "a":
		if href := strings.TrimSpace(attr(node, "href")); markdown.IsExternalURL(href) {
			var id string
			var classes []string
			var visible bool
			ctx.style, _, visible, id, classes = w.computeStyle(node, ctx)
			if !visible {
				return
			}
			if w.pushAncestor(node.Data, id, classes) {
				defer func() { w.ancestors = w.ancestors[:len(w.ancestors)-1] }()
			}
			var childRuns []markdown.Run
			for c := node.FirstChild; c != nil; c = c.NextSibling {
				w.inline(c, ctx, sup, sub, &childRuns)
			}
			for _, r := range markdown.Normalize(childRuns) {
				switch r.Kind {
				case markdown.RunText, markdown.RunCode:
					*runs = append(*runs, markdown.Run{Kind: markdown.RunLink, Style: r.Style, Text: r.Text, URL: href})
				default:
					*runs = append(*runs, r)
				}
			}
			return
		}
	}

	parentStyle := ctx.style
	var id string
	var classes []string
	var visible bool
	ctx.style, _, visible, id, classes = w.computeStyle(node, ctx)
	if !visible {
		return
	}
	if node.Data == "span" && !ctx.style.float && ctx.style.size >= 1.6 && parentStyle.size < 1.6 &&
		markdown.PlainText(*runs) == "" && isRaisedCapText(textOf(node)) {
		sibBold, sibItalic := w.nextInlineStyle(node, ctx, parentStyle)
		ctx.style.bold = parentStyle.bold || sibBold
		ctx.style.italic = sibItalic
	}
	if w.pushAncestor(node.Data, id, classes) {
		defer func() { w.ancestors = w.ancestors[:len(w.ancestors)-1] }()
	}
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		w.inline(c, ctx, sup, sub, runs)
	}
}

// isRaisedCapText reports whether s is a single initial letter (with optional opening quote/dash)
// used for non-floated CSS raised/drop caps.
func isRaisedCapText(s string) bool {
	s = strings.TrimSpace(s)
	letters, total := 0, 0
	for _, r := range s {
		total++
		switch {
		case unicode.IsLetter(r):
			letters++
		case letters == 0 && unicode.IsPunct(r):
		default:
			return false
		}
	}
	return letters == 1 && total <= 3
}

func (w *walker) nextInlineStyle(node *html.Node, ctx walkContext, parentStyle style) (bold, italic bool) {
	for sib := node.NextSibling; sib != nil; sib = sib.NextSibling {
		if sib.Type == html.TextNode {
			if strings.TrimSpace(sib.Data) == "" {
				continue
			}
			return parentStyle.bold, parentStyle.italic
		}
		if sib.Type == html.ElementNode {
			if strings.TrimSpace(textOf(sib)) == "" {
				continue
			}
			sibCtx := ctx
			sibCtx.style = parentStyle
			st, _, _, _, _ := w.computeStyle(sib, sibCtx)
			return st.bold, st.italic
		}
	}
	return parentStyle.bold, parentStyle.italic
}

func (w *walker) computeStyle(node *html.Node, ctx walkContext) (computed style, action string, visible bool, id string, classes []string) {
	id = attr(node, "id")
	classes = strings.Fields(attr(node, "class"))
	computed = w.sheet.computeWithAncestors(ctx.style, w.ancestors, node.Data, id, classes, attr(node, "style"))

	for _, cls := range classes {
		if mapped := w.unpacker.opt.Map[cls]; mapped != "" {
			action = mapped
			continue
		}
		if !w.sheet.classes[cls] && (node.Data == "p" || node.Data == "div" || node.Data == "span") {
			target := w.unknown
			if target == nil {
				target = w.unpacker.unknown
			}
			stat := target[cls]
			if stat == nil {
				r := []rune(textOf(node))
				sample := string(r)
				if len(r) > 57 {
					sample = string(r[:57]) + "..."
				}
				stat = &classStat{sample: sample}
				target[cls] = stat
			}
			stat.count++
		}
	}
	return computed, action, action != "drop" && !computed.hidden, id, classes
}

// block recursively converts a block-level HTML subtree into unpackBlocks.
func (w *walker) block(node *html.Node, ctx walkContext) {
	if node == w.skipNode {
		return
	}
	if w.unpacker.noteBodies[node] && node != w.allowNote {
		w.skippedNotes = true
		return
	}
	st, action, visible, id, classes := w.computeStyle(node, ctx)
	if !visible || (node.Data == "nav" && hasAttrToken(node, "epub:type", "toc")) {
		return
	}

	ctx.style = st
	ctx.inset = ctx.inset || st.inset
	switch node.Data {
	case "ol":
		ctx.orderedList = true
		ctx.listDepth++
		start := 0
		if n, err := strconv.Atoi(strings.TrimSpace(attr(node, "start"))); err == nil && n > 1 {
			start = n
		}
		ctx.listStart = &start
	case "ul":
		ctx.orderedList = false
		ctx.listDepth++
		ctx.listStart = nil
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

	if w.pushAncestor(node.Data, id, classes) {
		defer func() { w.ancestors = w.ancestors[:len(w.ancestors)-1] }()
	}

	switch {
	case node.Data == "hr":
		w.blocks = append(w.blocks, unpackBlock{block: markdown.Block{Kind: markdown.KindBreak}})
		return
	case node.Data == "pre":
		w.walkPre(node, ctx)
		return
	case level > 0:
		w.walkHeading(node, ctx, level, action)
		return
	case node.Data == "table":
		w.walkTable(node, ctx)
		return
	case node.Data == "li":
		w.walkListItem(node, ctx)
		return
	}

	blocksBefore := len(w.blocks)
	var runs []markdown.Run
	sawChildBlock, sawLineBreak := false, false
	inlineCtx := w.inlineContext(ctx)

	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if c == w.skipNode {
			continue
		}
		if isBlock(c) {
			w.paragraph(runs, ctx, markdown.KindParagraph)
			runs = nil
			sawChildBlock = true
			w.block(c, ctx)
			continue
		}
		if c.Type == html.ElementNode && c.Data == "br" {
			sawLineBreak = true
		}
		w.inline(c, inlineCtx, false, false, &runs)
	}
	w.paragraph(runs, ctx, markdown.KindParagraph)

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

// ============================================================================
// Headings, Lists & Tables
// ============================================================================

// walkPre extracts literal preformatted text from <pre>, preserving line breaks as a KindCode block.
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

// walkListItem flattens <p>-wrapped list content into one item while hoisting non-paragraph blocks.
func (w *walker) walkListItem(node *html.Node, ctx walkContext) {
	if ctx.orderedList {
		if n, err := strconv.Atoi(strings.TrimSpace(attr(node, "value"))); err == nil && n > 1 {
			v := n
			ctx.listStart = &v
		}
	}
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

	inlineCtx := w.inlineContext(ctx)
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if c == w.skipNode {
			continue
		}
		if !isBlock(c) {
			w.inline(c, inlineCtx, false, false, &inlineBuf)
			continue
		}
		flushInline()
		sub := &walker{
			unpacker:  w.unpacker,
			file:      w.file,
			sheet:     w.sheet,
			unknown:   w.unknown,
			ancestors: w.ancestors,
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

// walkHeading collects heading runs (clearing default heading bold/italic) and separates inline images.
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

// collectCellRuns flattens block children inside a table cell into space-separated inline runs.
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
			st, _, visible, id, classes := w.computeStyle(c, ctx)
			if !visible {
				continue
			}
			childCtx := ctx
			childCtx.style = st
			pushed := w.pushAncestor(c.Data, id, classes)
			w.collectCellRuns(c, childCtx, sup, sub, runs)
			if pushed {
				w.ancestors = w.ancestors[:len(w.ancestors)-1]
			}
			continue
		}
		w.inline(c, ctx, sup, sub, runs)
	}
}

// walkTable converts a <table> (direct rows only, skipping hidden rows/cells) into a KindTable block.
func (w *walker) walkTable(tableNode *html.Node, ctx walkContext) {
	for c := tableNode.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "caption" {
			st, _, visible, id, classes := w.computeStyle(c, ctx)
			if !visible {
				continue
			}
			capCtx := ctx
			capCtx.style = st
			pushed := w.pushAncestor(c.Data, id, classes)
			var capRuns []markdown.Run
			w.collectCellRuns(c, w.inlineContext(capCtx), false, false, &capRuns)
			if pushed {
				w.ancestors = w.ancestors[:len(w.ancestors)-1]
			}
			w.paragraph(capRuns, capCtx, markdown.KindParagraph)
		}
	}

	var rows [][][]markdown.Run
	hasHeader := false
	for _, rowNode := range collectTableRows(tableNode) {
		if _, _, rowVisible, _, _ := w.computeStyle(rowNode, ctx); !rowVisible {
			continue
		}
		var cells [][]markdown.Run
		allTH := true
		for c := rowNode.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
				st, _, cellVisible, id, classes := w.computeStyle(c, ctx)
				if !cellVisible {
					continue
				}
				allTH = allTH && c.Data == "th"
				cellCtx := ctx
				cellCtx.style = st
				pushed := w.pushAncestor(c.Data, id, classes)
				var runs []markdown.Run
				w.collectCellRuns(c, cellCtx, false, false, &runs)
				if pushed {
					w.ancestors = w.ancestors[:len(w.ancestors)-1]
				}
				cells = append(cells, markdown.Normalize(runs))
				if span, err := strconv.Atoi(strings.TrimSpace(attr(c, "colspan"))); err == nil && span > 1 {
					for range min(span, 32) - 1 {
						cells = append(cells, nil)
					}
				}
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
