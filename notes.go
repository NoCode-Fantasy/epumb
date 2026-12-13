// notes.go: dipnot tespiti ve gövdeleri.
package main

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var noteTextRe = regexp.MustCompile(`^[\[(]?(\d{1,4}|\*{1,3}|†|‡)[\])]?$`)

func (u *unpacker) findNotes(docs map[string]*html.Node) {
	ids := map[string]*html.Node{}
	for file, d := range docs {
		each(d, func(n *html.Node) {
			if id := attr(n, "id"); id != "" {
				ids[file+"#"+id] = n
			}
		})
	}
	inNote := func(n *html.Node) bool {
		for ; n != nil; n = n.Parent {
			if u.notes[n] {
				return true
			}
		}
		return false
	}
	bodies := map[*html.Node]string{}
	for _, file := range u.book.Spine {
		d := docs[file]
		if d == nil {
			continue
		}
		each(d, func(a *html.Node) {
			if a.Data != "a" || a.Type != html.ElementNode || inNote(a) {
				return
			}
			isRef := attr(a, "epub:type") == "noteref"
			if !strings.Contains(attr(a, "href"), "#") || (!isRef && !noteTextRe.MatchString(textOf(a))) {
				return
			}
			f, frag := resolve(file, attr(a, "href"))
			t := ids[f+"#"+frag]
			for t != nil && !(t.Type == html.ElementNode && blockTags[t.Data]) {
				t = t.Parent
			}
			if t == nil || t.Data == "body" || (len(t.Data) == 2 && t.Data[0] == 'h') || inNote(t) && bodies[t] == "" {
				return
			}
			for p := a; p != nil; p = p.Parent {
				if p == t {
					return
				}
			}
			id := bodies[t]
			if id == "" {
				// Not, hedef bağlantının kendisiyle başlamıyorsa ve çok uzunsa not sayma.
				if len(textOf(t)) > 3000 {
					return
				}
				id = strconv.Itoa(len(u.list) + 1)
				bodies[t], u.notes[t] = id, true
				u.list = append(u.list, struct {
					file string
					node *html.Node
					id   string
				}{f, t, id})
			}
			u.refs[a] = id
		})
	}
}

var noteMarkRe = regexp.MustCompile(`^(<sup>)?(\[\^\d+\]|\\?\[?(\d{1,4}|(\\\*){1,3}|†|‡)[\]).]?)(</sup>)?\s*`)

// noteText dipnot gövdesini tek satırlık Markdown'a çevirir.
func (u *unpacker) noteText(file string, n *html.Node) string {
	u.file = file
	delete(u.notes, n) // gezici not gövdelerini atlar; bunu gezsin
	defer func() { u.notes[n] = true }()
	w := &walker{u: u}
	w.block(n, ctx{})
	var parts []string
	for _, b := range w.blocks {
		if len(b.Runs) > 0 {
			parts = append(parts, strings.ReplaceAll(inlineMD(b.Runs), "\\\n", " "))
		}
	}
	text := strings.Join(parts, " ")
	if text == "" { // örn. display:none ile gizlenmiş not
		text = escapeText(textOf(n))
	}
	return noteMarkRe.ReplaceAllString(text, "") // geri dönüş numarasını at
}
