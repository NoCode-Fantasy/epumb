// dom.go: XHTML parsing and lightweight HTML DOM traversal helpers.
package unpack

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var (
	selfCloseRe = regexp.MustCompile(`<([A-Za-z][\w:-]*)((?:\s[^<>]*?)?)\s*/>`)
	voidTags    = map[string]bool{
		"br": true, "img": true, "hr": true, "meta": true,
		"link": true, "input": true, "col": true, "wbr": true,
	}
	blockTags = map[string]bool{
		"address": true, "article": true, "aside": true, "blockquote": true, "body": true,
		"center": true, "dd": true, "div": true, "dl": true, "dt": true, "figcaption": true,
		"figure": true, "footer": true, "h1": true, "h2": true, "h3": true, "h4": true,
		"h5": true, "h6": true, "header": true, "hr": true, "li": true, "main": true,
		"nav": true, "ol": true, "p": true, "pre": true, "section": true, "table": true, "ul": true,
	}
)

// parseXHTML parses XHTML using Go's lenient HTML5 parser.
// Self-closing non-void XHTML tags like <a id="x"/> are expanded first so HTML5
// does not treat subsequent elements as children of the anchor.
func parseXHTML(data []byte) (*html.Node, error) {
	expanded := selfCloseRe.ReplaceAllFunc(data, func(match []byte) []byte {
		groups := selfCloseRe.FindSubmatch(match)
		tagName := strings.ToLower(string(groups[1]))
		if voidTags[tagName] {
			return match
		}
		return fmt.Appendf(nil, "<%s%s></%s>", groups[1], groups[2], groups[1])
	})
	return html.Parse(bytes.NewReader(expanded))
}

func attr(node *html.Node, key string) string {
	for _, a := range node.Attr {
		fullKey := a.Key
		if a.Namespace != "" {
			fullKey = a.Namespace + ":" + fullKey
		}
		if fullKey == key {
			return a.Val
		}
	}
	return ""
}

func each(node *html.Node, fn func(*html.Node)) {
	fn(node)
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		each(child, fn)
	}
}

func findElement(root *html.Node, tag string) *html.Node {
	var found *html.Node
	each(root, func(node *html.Node) {
		if found == nil && node.Type == html.ElementNode && node.Data == tag {
			found = node
		}
	})
	return found
}

func textOf(node *html.Node) string {
	var builder strings.Builder
	each(node, func(x *html.Node) {
		if x.Type == html.TextNode {
			builder.WriteString(x.Data)
		}
	})
	return strings.Join(strings.Fields(builder.String()), " ")
}

func isBlock(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	if blockTags[node.Data] {
		return true
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if isBlock(child) {
			return true
		}
	}
	return false
}

// headingLevel returns 1..6 for HTML heading tags h1..h6, or 0 otherwise.
func headingLevel(tag string) int {
	if len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6' {
		return int(tag[1] - '0')
	}
	return 0
}
