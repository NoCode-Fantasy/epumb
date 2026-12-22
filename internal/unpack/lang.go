// lang.go: Centralized language-aware normalization, boilerplate regexes, and token matchers.
package unpack

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// ============================================================================
// Normalization & Token Matching
// ============================================================================

// lowerForLang lowercases s using Turkish casing rules when lang starts with "tr".
func lowerForLang(s, lang string) string {
	if strings.HasPrefix(strings.ToLower(lang), "tr") {
		return strings.ToLowerSpecial(unicode.TurkishCase, s)
	}
	return strings.ToLower(s)
}

var foldDiacritics = strings.NewReplacer(
	"ı", "i", "ğ", "g", "ü", "u", "ş", "s", "ö", "o", "ç", "c", "\u0307", "",
	"ä", "a", "ß", "ss", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"á", "a", "à", "a", "â", "a", "ã", "a", "ą", "a",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o",
	"ú", "u", "ù", "u", "û", "u",
	"ñ", "n", "ń", "n", "ć", "c", "ł", "l", "ś", "s", "ź", "z", "ż", "z",
)

// normalizeKey strips punctuation/whitespace and folds Latin/Turkish diacritics for fuzzy matching.
func normalizeKey(s, lang string) string {
	folded := foldDiacritics.Replace(lowerForLang(s, lang))
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, folded)
}

// tokenizeClasses splits class/id/filename strings on whitespace, '-', '_', and '/',
// folds Turkish/Latin diacritics, and yields both each token and its alpha prefix
// when trailing digits are present (e.g. "part1" -> "part1", "part").
func tokenizeClasses(raw string) []string {
	if raw == "" {
		return nil
	}
	folded := foldDiacritics.Replace(lowerForLang(raw, "tr"))
	parts := strings.FieldsFunc(folded, func(r rune) bool {
		return unicode.IsSpace(r) || r == '-' || r == '_' || r == '/' || r == '.'
	})
	out := make([]string, 0, len(parts)*2)
	for _, tok := range parts {
		if tok == "" {
			continue
		}
		out = append(out, tok)
		trimmed := strings.TrimRightFunc(tok, unicode.IsDigit)
		if trimmed != "" && trimmed != tok {
			out = append(out, trimmed)
		}
	}
	return out
}

// hasClassToken reports whether any normalized token of raw exactly matches one of targets.
func hasClassToken(raw string, targets ...string) bool {
	tokens := tokenizeClasses(raw)
	for _, tok := range tokens {
		if slices.Contains(targets, tok) {
			return true
		}
	}
	return false
}

// hasAttrToken reports whether node carries attrName with an exact space-separated token in targets.
// When attrName is "epub:type", it also checks "type" and any "*:type" namespaced attribute.
func hasAttrToken(node *html.Node, attrName string, targets ...string) bool {
	for _, a := range node.Attr {
		key := a.Key
		if a.Namespace != "" {
			key = a.Namespace + ":" + key
		}
		keyLower := strings.ToLower(key)
		match := keyLower == attrName
		if !match && attrName == "epub:type" {
			match = keyLower == "type" || strings.HasSuffix(keyLower, ":type")
		}
		if !match {
			continue
		}
		for _, tok := range strings.Fields(strings.ToLower(a.Val)) {
			if slices.Contains(targets, tok) {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// Multilingual Boilerplate Patterns
// ============================================================================

var (
	noteClassTokens = []string{
		"fn", "ftn", "note", "notes", "footnote", "footnotes",
		"endnote", "endnotes", "rearnote", "rearnotes",
		"dipnot", "dipnotlar", "noteref", "fnote", "enote",
	}
	indexClassTokens = []string{
		"index", "dizin", "register", "stichwortverzeichnis",
	}
)

// Patterns recognize common non-book boilerplate pages and back-matter headings
// across major languages (EN, TR, DE, FR, ES, IT, PT, NL, PL, RU).
var (
	junkFileRe   = regexp.MustCompile(`^(toc|nav|contents|icindekiler|inhalt|sommaire|indice|sumario|inhoud|copyright|kunye|impressum|colophon|title|titlepage|halftitle|ickapak)\d*$|aboutthe(author|publisher)|about_the_(author|publisher)|otherbooks|alsoby|_(cop|toc|tp|adc|ath)_`)
	junkHeadRe   = regexp.MustCompile(`^(contents|tableofcontents|icindekiler|inhalt|inhaltsverzeichnis|sommaire|tabledesmatieres|indice|sumario|inhoud|spistresci|содержание|оглавление|copyright|kunye|impressum|colophon|titlepage|abouttheauthor|aboutthepublisher|alsoby.*|otherbooks.*|bythesameauthor|booksby.*|yazarhakkinda|yazarindiger.*|uberdenautor|aproposdelauteur|sobreelautor|sobreoautor)$`)
	backMatterRe = regexp.MustCompile(`^(sondeyis|sonsoz|epilog|epilogue|epilogo|nachwort|postface|posfacio|afterword|ek|ekler|appendix.*|anhang.*|annexe.*|apendice.*|appendice.*|glossary|sozluk|glossar|glossaire|glosario|glossario|tesekkur|acknowledge?ments?|danksagung|remerciements|agradecimientos|agradecimentos|эпилог|послесловие|приложение|глоссарий)$`)

	copyrightStrongRe = regexp.MustCompile(`all rights reserved|tum haklari saklidir|(?:turkce )?(?:yayim|yayin|telif) haklari|hicbir bicimde[^\n]*cogaltilamaz|alle rechte vorbehalten|tous droits reserves|todos los derechos reservados|tutti i diritti riservati|todos os direitos reservados|все права защищены|(?:yayinci|matbaa) sertifika no`)
	isbnRe            = regexp.MustCompile(`\b(?:e-?isbn|isbn|issn)\b`)
	colophonMetaRe    = regexp.MustCompile(`\b(?:first published|printed in|yayina hazirlik|sayfa duzeni|kapak tasarimi|birinci baski|\d+\.\s*baski)\b`)
	translatorLineRe  = regexp.MustCompile(`^(?:ceviri|ceviren|turkcesi|translated by|translator|ubersetzung|traduction|traduccion|traduzione)\b`)

	titlePageTokens = map[string]bool{
		"baski": true, "basim": true, "edition": true, "kitaplar": true, "kitaplari": true,
		"yayinlari": true, "yayinevi": true, "yayincilik": true, "yayin": true,
		"books": true, "press": true, "publishing": true, "verlag": true, "editions": true,
	}
)

// isLikelyCoverPage reports whether a filename or image path suggests a book cover page.
func isLikelyCoverPage(filePath, imgSrc string) bool {
	for _, s := range []string{strings.ToLower(path.Base(filePath)), strings.ToLower(path.Base(imgSrc))} {
		if strings.Contains(s, "cover") || strings.Contains(s, "kapak") || strings.Contains(s, "titlepage") {
			return true
		}
	}
	return false
}
