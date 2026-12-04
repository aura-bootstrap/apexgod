package subtitletext

import (
	"html"
	"regexp"
	"strings"
	"unicode"
)

var (
	assDrawingPattern   = regexp.MustCompile(`(?is)\{\\p\s*[1-9][^{}]*\}.*?(?:\{\\p\s*0[^{}]*\}|$)`)
	assOverridePattern  = regexp.MustCompile(`\{\\[^{}]*\}`)
	htmlTagPattern      = regexp.MustCompile(`(?i)</?[a-z][^>]*>`)
	vttTimestampPattern = regexp.MustCompile(`<(?:[0-9]{2,}:)?[0-9]{2}:[0-9]{2}[.,][0-9]{3}>`)
)

// CleanTranscriptText removes transport/markup residue rather than rewriting
// linguistic content. The fixed-point implementation is idempotent, including
// for nested HTML entities such as &amp;lt;b&amp;gt;.
func CleanTranscriptText(text string) string {
	for {
		cleaned := cleanTranscriptTextOnce(text)
		if cleaned == text {
			return cleaned
		}
		text = cleaned
	}
}

func cleanTranscriptTextOnce(text string) string {
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = assDrawingPattern.ReplaceAllString(text, "")
	text = assOverridePattern.ReplaceAllString(text, "")
	text = strings.ReplaceAll(text, `\N`, "\n")
	text = strings.ReplaceAll(text, `\n`, "\n")
	text = strings.ReplaceAll(text, `\h`, " ")
	text = html.UnescapeString(text)
	text = vttTimestampPattern.ReplaceAllString(text, "")
	text = htmlTagPattern.ReplaceAllString(text, "")

	lines := strings.Split(text, "\n")
	cleanLines := make([]string, 0, len(lines))
	for _, line := range lines {
		var normalized strings.Builder
		for _, r := range line {
			switch {
			case r == '\t':
				normalized.WriteRune(' ')
			case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
				// Includes bidi/zero-width controls, which are transport or
				// rendering instructions rather than visible dialogue.
				continue
			default:
				normalized.WriteRune(r)
			}
		}
		fields := strings.Fields(normalized.String())
		if len(fields) == 0 {
			continue
		}
		cleanLines = append(cleanLines, strings.Join(fields, " "))
	}
	return strings.TrimSpace(strings.Join(cleanLines, "\n"))
}
