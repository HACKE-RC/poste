package ui

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
)

// Plain-text mail written in Markdown, such as GitHub notices, developer
// lists and many newsletters, reads better with its headings, lists, code
// and tables drawn. Such a body becomes HTML here and goes through the
// styled HTML reader, so it looks like any other styled mail. Raw HTML in
// the text is dropped, and single line breaks stay, so signatures and
// hard-wrapped lines keep their shape.

var markdown = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Linkify),
	goldmark.WithRendererOptions(html.WithHardWraps()),
)

var (
	markdownStrong = []*regexp.Regexp{
		regexp.MustCompile(`(?m)^#{1,6} \S`),          // a heading
		regexp.MustCompile("(?m)^ {0,3}```"),          // a code fence
		regexp.MustCompile(`(?m)^\|? *:?-{3,}:? *\|`), // a table's rule
	}
	markdownWeak = []*regexp.Regexp{
		regexp.MustCompile(`\[[^\]\n]+\]\([^)\s]+\)`), // a link
		regexp.MustCompile(`\*\*[^*\n]+\*\*`),         // bold
		regexp.MustCompile("`[^`\n]+`"),               // inline code
	}
)

// looksLikeMarkdown reports a body with a heading, fence or table, or with
// two of links, bold and inline code. Dashed lists and one bold word are
// ordinary plain mail.
func looksLikeMarkdown(body string) bool {
	for _, re := range markdownStrong {
		if re.MatchString(body) {
			return true
		}
	}
	kinds := 0
	for _, re := range markdownWeak {
		if re.MatchString(body) {
			kinds++
		}
	}
	return kinds >= 2
}

// markdownHTML is the body as HTML, or "" when it does not read as
// Markdown.
func markdownHTML(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if !looksLikeMarkdown(body) {
		return ""
	}
	var out bytes.Buffer
	if err := markdown.Convert([]byte(body), &out); err != nil {
		return ""
	}
	// The newline after a hard break would read as a space on the next line.
	return strings.ReplaceAll(out.String(), "<br>\n", "<br>")
}
