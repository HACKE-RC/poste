package mailbox

import "strings"

type QuotePart struct{ Header, Body string }

// ReplyParts only separates recognizable reply boundaries. It never deletes text
// or treats a forwarded message as a duplicate of this conversation.
func ReplyParts(body string) (string, []QuotePart) {
	lines := strings.Split(body, "\n")
	var parts []QuotePart
	start := 0
	latest := ""
	for i := 0; i < len(lines); i++ {
		header, count := replyHeader(lines[i:])
		if count == 0 {
			continue
		}
		chunk := strings.TrimSpace(strings.Join(lines[start:i], "\n"))
		if len(parts) > 0 && parts[len(parts)-1].Header == "Original message" && chunk == "" {
			parts[len(parts)-1].Header = header
			i += count - 1
			start = i + 1
			continue
		}
		if len(parts) == 0 {
			latest = chunk
		} else {
			parts[len(parts)-1].Body = chunk
		}
		parts = append(parts, QuotePart{Header: header})
		i += count - 1
		start = i + 1
	}
	if len(parts) == 0 {
		return body, nil
	}
	parts[len(parts)-1].Body = strings.TrimSpace(strings.Join(lines[start:], "\n"))
	return latest, parts
}
func Unquote(line string) string {
	// Preserve ordinary/code indentation; remove only explicit email quote rails.
	s := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(s, ">") {
		return line
	}
	for strings.HasPrefix(s, ">") {
		s = strings.TrimPrefix(s, ">")
		s = strings.TrimLeft(s, " \t")
	}
	return s
}
func replyHeader(lines []string) (string, int) {
	first := strings.TrimSpace(Unquote(lines[0]))
	if first == "" {
		return "", 0
	}
	switch first[0] {
	case '-', '_', 'O', 'o', 'F', 'f':
	default:
		return "", 0
	}
	if strings.HasPrefix(first, "On ") {
		header := first
		for n := 1; n <= min(5, len(lines)); n++ {
			if strings.HasSuffix(header, "wrote:") {
				return header, n
			}
			if n == min(5, len(lines)) || strings.TrimSpace(Unquote(lines[n])) == "" {
				break
			}
			header += " " + strings.TrimSpace(Unquote(lines[n]))
		}
		return "", 0
	}
	lower := strings.ToLower(first)
	if strings.Trim(lower, "- _") == "original message" {
		return "Original message", 1
	}
	if strings.HasPrefix(lower, "from:") {
		var header []string
		fields := 0
		for _, l := range lines[:min(8, len(lines))] {
			s := strings.TrimSpace(Unquote(l))
			key, _, ok := strings.Cut(s, ":")
			if !ok {
				break
			}
			switch strings.ToLower(key) {
			case "from", "sent", "date", "to", "cc", "subject":
				fields++
			default:
				return "", 0
			}
			header = append(header, s)
		}
		if fields >= 3 {
			return strings.Join(header, "\n"), len(header)
		}
	}
	return "", 0
}
