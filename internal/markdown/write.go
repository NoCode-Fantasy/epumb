// write.go: Serializes Blocks and Runs into clean, round-trip-safe Markdown.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// EscapeText escapes Markdown-significant punctuation so literal characters survive round-trips.
func EscapeText(s string) string {
	runes := []rune(s)
	var builder strings.Builder
	builder.Grow(len(s))

	for i, ch := range runes {
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}

		needsEscape := ch == '\\' || ch == '*' || ch == '_' ||
			(ch == '<' && (next == '/' || unicode.IsLetter(next))) ||
			(ch == '[' && (next == '^' || (i > 0 && runes[i-1] == '!')))

		if needsEscape {
			builder.WriteByte('\\')
		}
		builder.WriteRune(ch)
	}
	return builder.String()
}

var blockStartRe = regexp.MustCompile(`^(#|- |:::|\||---|!\[|\[\^)`)

func guardBlockStart(line string) string {
	if blockStartRe.MatchString(line) && !strings.HasPrefix(line, "![](") && !strings.HasPrefix(line, "[^") {
		return "\\" + line
	}
	return line
}

// InlineMD serializes a slice of Runs into inline Markdown syntax.
func InlineMD(runs []Run) string {
	var builder strings.Builder

	for _, run := range runs {
		switch {
		case run.Img != "":
			fmt.Fprintf(&builder, "![](%s)", run.Img)
		case run.Note != "":
			fmt.Fprintf(&builder, "[^%s]", run.Note)
		case run.Text == "\n":
			builder.WriteString("\\\n")
		default:
			core := strings.TrimSpace(run.Text)
			if core == "" {
				builder.WriteString(run.Text)
				continue
			}

			// Keep surrounding spaces outside formatting markers (e.g. " _word_ ", not "_ word _").
			leadIdx := strings.Index(run.Text, core)
			lead := run.Text[:leadIdx]
			trail := run.Text[leadIdx+len(core):]

			builder.WriteString(lead)
			if run.U {
				builder.WriteString("<u>")
			}
			if run.Sup {
				builder.WriteString("<sup>")
			}
			if run.Sub {
				builder.WriteString("<sub>")
			}
			if run.B {
				builder.WriteString("**")
			}
			if run.I {
				builder.WriteString("_")
			}

			builder.WriteString(EscapeText(core))

			if run.I {
				builder.WriteString("_")
			}
			if run.B {
				builder.WriteString("**")
			}
			if run.Sub {
				builder.WriteString("</sub>")
			}
			if run.Sup {
				builder.WriteString("</sup>")
			}
			if run.U {
				builder.WriteString("</u>")
			}
			builder.WriteString(trail)
		}
	}

	result := builder.String()
	if !strings.Contains(result, "\n") {
		return result
	}

	// Guard continuation lines after hard line breaks so external Markdown viewers
	// do not misinterpret them as block-level syntax (e.g. "- dialogue").
	lines := strings.Split(result, "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = guardBlockStart(lines[i])
	}
	return strings.Join(lines, "\n")
}

func formatTableCell(runs []Run) string {
	cell := strings.ReplaceAll(InlineMD(runs), "\\\n", " ")
	return strings.ReplaceAll(cell, "|", `\|`)
}

// WriteBlocks serializes Blocks into Markdown, grouping adjacent blocks with the same Wrap into one ::: fence.
func WriteBlocks(builder *strings.Builder, blocks []Block) {
	currentWrap := ""
	var prevKind BlockKind

	for _, block := range blocks {
		if block.Wrap != currentWrap {
			if currentWrap != "" {
				builder.WriteString(":::\n\n")
			}
			if block.Wrap != "" {
				fmt.Fprintf(builder, "::: %s\n\n", block.Wrap)
			}
			currentWrap = block.Wrap
			prevKind = ""
		}

		// Add a blank line after a list ends before a non-list block.
		if prevKind == KindListItem && block.Kind != KindListItem {
			builder.WriteByte('\n')
		}

		switch block.Kind {
		case KindHeading:
			var noteRuns []Run
			for _, run := range block.Runs {
				if run.Note != "" {
					noteRuns = append(noteRuns, run)
				}
			}
			hashes := strings.Repeat("#", block.Level)
			fmt.Fprintf(builder, "%s %s%s\n\n", hashes, EscapeText(PlainText(block.Runs)), InlineMD(noteRuns))

		case KindParagraph:
			builder.WriteString(guardBlockStart(InlineMD(block.Runs)))
			builder.WriteString("\n\n")

		case KindListItem:
			builder.WriteString("- ")
			builder.WriteString(InlineMD(block.Runs))
			builder.WriteByte('\n')

		case KindBreak:
			builder.WriteString("* * *\n\n")

		case KindPage:
			builder.WriteString("---\n\n")

		case KindImage:
			fmt.Fprintf(builder, "![](%s)\n\n", block.Src)

		case KindTable:
			for rowIdx, row := range block.Rows {
				builder.WriteString("| ")
				for colIdx, cell := range row {
					if colIdx > 0 {
						builder.WriteString(" | ")
					}
					builder.WriteString(formatTableCell(cell))
				}
				builder.WriteString(" |\n")

				if block.Header && rowIdx == 0 && len(row) > 0 {
					builder.WriteByte('|')
					for range len(row) {
						builder.WriteString(" --- |")
					}
					builder.WriteByte('\n')
				}
			}
			builder.WriteByte('\n')
		}

		prevKind = block.Kind
	}

	if currentWrap != "" {
		builder.WriteString(":::\n\n")
	}
}
