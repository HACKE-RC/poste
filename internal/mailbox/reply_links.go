package mailbox

import (
	"bufio"
	"io"
	"net/textproto"
	"regexp"
	"strings"

	"github.com/emersion/go-imap"
)

var bracketedID = regexp.MustCompile(`<([^<>\s]+)>`)

func MessageIDs(value string) []string {
	var ids []string
	for _, match := range bracketedID.FindAllStringSubmatch(value, -1) {
		ids = append(ids, match[1])
	}
	if len(ids) == 0 {
		value = strings.TrimSpace(value)
		if strings.Contains(value, "@") && !strings.ContainsAny(value, "<> \t\r\n") {
			ids = append(ids, value)
		}
	}
	return ids
}

func replyHeaderSection() *imap.BodySectionName {
	return &imap.BodySectionName{BodyPartName: imap.BodyPartName{Specifier: imap.HeaderSpecifier, Fields: []string{"IN-REPLY-TO", "REFERENCES"}}, Peek: true, Partial: []int{0, 64 << 10}}
}
func readReplyHeaders(r io.Reader, m *Message) {
	if r == nil {
		return
	}
	h, err := textproto.NewReader(bufio.NewReader(io.LimitReader(r, 64<<10))).ReadMIMEHeader()
	if err != nil {
		return
	}
	m.ReplyHeadersKnown = true
	if v := h.Get("In-Reply-To"); v != "" {
		m.InReplyTo = Clean(v)
	}
	m.References = Clean(h.Get("References"))
}

type ReplyState string

const (
	ReplyUnknown  ReplyState = "unknown"
	ReplyInvalid  ReplyState = "invalid"
	ReplyNone     ReplyState = "none"
	ReplyMultiple ReplyState = "multiple"
	ReplyMissing  ReplyState = "missing"
	ReplySelf     ReplyState = "self"
	ReplyLinked   ReplyState = "linked"
)

// Parent indexes refer to the supplied entries, never to their date ordering.
// Missing direct parents must not be replaced with another loaded ancestor.
type ReplyLink struct {
	Parent int
	State  ReplyState
}

func ReplyLinks(entries []ThreadEntry) []ReplyLink {
	index := make(map[string]int)
	for i, e := range entries {
		ids := MessageIDs(e.MessageID)
		if len(ids) != 1 {
			continue
		}
		if _, exists := index[ids[0]]; exists {
			index[ids[0]] = -1
		} else {
			index[ids[0]] = i
		}
	}
	links := make([]ReplyLink, len(entries))
	for i, e := range entries {
		links[i] = ReplyLink{-1, ReplyUnknown}
		parents := MessageIDs(e.InReplyTo)
		if len(parents) == 0 && e.InReplyTo != "" {
			links[i].State = ReplyInvalid
			continue
		}
		refs := MessageIDs(e.References)
		if len(parents) == 0 && len(refs) > 0 {
			parents = refs[len(refs)-1:]
		}
		if len(parents) == 0 {
			if e.ReplyHeadersKnown {
				links[i].State = ReplyNone
			}
			continue
		}
		if len(parents) > 1 {
			links[i].State = ReplyMultiple
			continue
		}
		p, found := index[parents[0]]
		if !found {
			links[i].State = ReplyMissing
			continue
		}
		if p == i {
			links[i].State = ReplySelf
			continue
		}
		if p < 0 {
			links[i].State = ReplyInvalid
			continue
		}
		links[i] = ReplyLink{p, ReplyLinked}
	}
	// Malformed cyclic references should never create a navigable reply loop.
	// 0 = unvisited, 1 = on current path, 2 = verified acyclic or broken.
	visit := make([]uint8, len(links))
	pos := make([]int, len(links))
	var trail []int
	for i := range links {
		if visit[i] != 0 {
			continue
		}
		trail = trail[:0]
		for at := i; at >= 0; at = links[at].Parent {
			if visit[at] == 2 {
				break
			}
			if visit[at] == 1 {
				for _, node := range trail[pos[at]:] {
					links[node] = ReplyLink{-1, ReplyInvalid}
				}
				break
			}
			visit[at] = 1
			pos[at] = len(trail)
			trail = append(trail, at)
		}
		for _, node := range trail {
			visit[node] = 2
		}
	}
	return links
}
