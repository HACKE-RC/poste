package ui

import (
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func renderReply(body string, width int, folded bool) string {
	latest, quotes := mailbox.ReplyParts(body)
	if len(quotes) == 0 {
		return wrap(linkifyPlain(body), width)
	}
	var b strings.Builder
	b.WriteString(wrap(linkifyPlain(latest), width))
	if folded {
		b.WriteString("\n\n" + themeStyles().quiet.Render("Quoted history · v expand"))
		return b.String()
	}
	for _, q := range quotes {
		b.WriteString("\n\n" + readerDivider(width) + "\n" + themeStyles().strong.Render(wrap(q.Header, width)) + "\n\n")
		lines := strings.Split(q.Body, "\n")
		for i, line := range lines {
			lines[i] = mailbox.Unquote(line)
		}
		for i, line := range strings.Split(wrap(linkifyPlain(strings.Join(lines, "\n")), max(1, width-2)), "\n") {
			if i > 0 {
				b.WriteByte('\n')
			}
			paints := themeStyles().paints()
			b.WriteString(paints.rail(0) + paints.quoted.render(line))
		}
	}
	return b.String()
}
