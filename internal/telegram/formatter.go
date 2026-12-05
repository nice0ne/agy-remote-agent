package telegram

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	MaxTelegramMessageLen = 4096
	MaxMarkdownChunkLen   = 3400
)

func SplitMessage(text string, limit int) []string {
	if limit <= 0 {
		limit = MaxTelegramMessageLen
	}
	if len(text) <= limit {
		return []string{text}
	}
	var chunks []string
	for len(text) > limit {
		cut := limit
		// Prefer splitting at a newline near the boundary
		for i := limit - 1; i > limit-400 && i > 0; i-- {
			if text[i] == '\n' {
				cut = i + 1
				break
			}
		}
		chunks = append(chunks, text[:cut])
		text = text[cut:]
	}
	if len(text) > 0 {
		chunks = append(chunks, text)
	}
	return chunks
}

var (
	inlineCodeRe = regexp.MustCompile("`([^`\n]+)`")
	linkRe       = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
	boldRe       = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	strikeRe     = regexp.MustCompile(`~~([^~\n]+)~~`)
	italicRe     = regexp.MustCompile(`(^|[^\w*])\*([^*\n]+)\*([^\w*]|$)`)
	headingRe    = regexp.MustCompile(`^#{1,6}\s+(.+)$`)
	tableSepRe   = regexp.MustCompile(`^\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)+\|?$`)
)

// FormatTelegramHTML converts Markdown (including fenced code blocks, headings,
// blockquotes, inline styles, links, and Markdown tables) into Telegram-safe HTML.
// Markdown tables are rendered as aligned monospace <pre> blocks.
func FormatTelegramHTML(md string) string {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(md, "\n")

	var out []string
	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// 1. Fenced code block
		if strings.HasPrefix(trimmed, "```") {
			lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			var codeLines []string
			i++
			for i < len(lines) {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
					i++
					break
				}
				codeLines = append(codeLines, lines[i])
				i++
			}
			escapedCode := html.EscapeString(strings.Join(codeLines, "\n"))
			if lang != "" {
				out = append(out, `<pre><code class="language-`+html.EscapeString(lang)+`">`+escapedCode+`</code></pre>`)
			} else {
				out = append(out, `<pre><code>`+escapedCode+`</code></pre>`)
			}
			continue
		}

		// 2. Markdown table (header + separator + 0..N rows)
		if i+1 < len(lines) && strings.Contains(line, "|") && tableSepRe.MatchString(strings.TrimSpace(lines[i+1])) {
			var tableLines []string
			tableLines = append(tableLines, line)
			i += 2 // skip separator line
			for i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != "" {
				tableLines = append(tableLines, lines[i])
				i++
			}
			out = append(out, "<pre>"+html.EscapeString(formatASCIITable(tableLines))+"</pre>")
			continue
		}

		// 3. Blockquote
		if strings.HasPrefix(trimmed, ">") {
			var qLines []string
			for i < len(lines) {
				qt := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(qt, ">") {
					break
				}
				qBody := strings.TrimPrefix(qt, ">")
				qBody = strings.TrimPrefix(qBody, " ")
				qLines = append(qLines, formatInlineHTML(qBody))
				i++
			}
			out = append(out, "<blockquote>"+strings.Join(qLines, "\n")+"</blockquote>")
			continue
		}

		// 4. Heading
		if m := headingRe.FindStringSubmatch(trimmed); len(m) == 2 {
			out = append(out, "<b>"+formatInlineHTML(m[1])+"</b>")
			i++
			continue
		}

		// 5. Normal line
		out = append(out, formatInlineHTML(line))
		i++
	}

	return strings.Join(out, "\n")
}

func formatInlineHTML(line string) string {
	// Extract inline code spans first so markdown symbols inside code are not formatted.
	var codePlaceholders []string
	withPlaceholders := inlineCodeRe.ReplaceAllStringFunc(line, func(m string) string {
		inner := m[1 : len(m)-1]
		idx := len(codePlaceholders)
		codePlaceholders = append(codePlaceholders, "<code>"+html.EscapeString(inner)+"</code>")
		return fmt.Sprintf("\x00CODE%d\x00", idx)
	})

	// Escape HTML on the remaining text
	escaped := html.EscapeString(withPlaceholders)

	// Links, bold, strikethrough, italic
	escaped = linkRe.ReplaceAllString(escaped, `<a href="$2">$1</a>`)
	escaped = boldRe.ReplaceAllString(escaped, `<b>$1</b>`)
	escaped = strikeRe.ReplaceAllString(escaped, `<s>$1</s>`)
	escaped = italicRe.ReplaceAllString(escaped, `$1<i>$2</i>$3`)

	// Restore inline code spans
	for idx, codeHTML := range codePlaceholders {
		token := fmt.Sprintf("\x00CODE%d\x00", idx)
		escaped = strings.ReplaceAll(escaped, token, codeHTML)
	}
	return escaped
}

func formatASCIITable(rows []string) string {
	parsed := make([][]string, 0, len(rows))
	maxCols := 0
	for _, r := range rows {
		cells := splitTableRow(r)
		if len(cells) > maxCols {
			maxCols = len(cells)
		}
		parsed = append(parsed, cells)
	}
	widths := make([]int, maxCols)
	for _, row := range parsed {
		for c, cell := range row {
			w := utf8.RuneCountInString(cell)
			if w > widths[c] {
				widths[c] = w
			}
		}
	}

	var sb strings.Builder
	for rIdx, row := range parsed {
		for c := 0; c < maxCols; c++ {
			cell := ""
			if c < len(row) {
				cell = row[c]
			}
			pad := widths[c] - utf8.RuneCountInString(cell)
			if c > 0 {
				sb.WriteString(" | ")
			}
			sb.WriteString(cell)
			if pad > 0 {
				sb.WriteString(strings.Repeat(" ", pad))
			}
		}
		sb.WriteByte('\n')
		if rIdx == 0 {
			for c := 0; c < maxCols; c++ {
				if c > 0 {
					sb.WriteString("-+-")
				}
				sb.WriteString(strings.Repeat("-", widths[c]))
			}
			sb.WriteByte('\n')
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

func splitTableRow(row string) []string {
	trimmed := strings.TrimSpace(row)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	parts := strings.Split(trimmed, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}
