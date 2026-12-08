package mailbox

const PageSize = 20

// opaqueCursorService is implemented by providers whose Page.NextBefore cursor
// is an opaque token rather than a message UID.
type opaqueCursorService interface {
	opaqueCursors() bool
}

func hasOpaqueCursors(s Service) bool {
	p, ok := As[opaqueCursorService](s)
	return ok && p.opaqueCursors()
}

// SplitPages preserves UID cursors while dividing one fetch into display pages.
func SplitPages(result Page) []Page {
	if len(result.Messages) == 0 {
		return []Page{result}
	}
	var pages []Page
	for start := 0; start < len(result.Messages); start += PageSize {
		end := min(start+PageSize, len(result.Messages))
		p := Page{Messages: result.Messages[start:end], Total: result.Total, Validity: result.Validity, NextBefore: result.NextBefore, Notice: result.Notice}
		if end < len(result.Messages) {
			p.NextBefore = result.Messages[end-1].UID
		}
		pages = append(pages, p)
	}
	return pages
}
