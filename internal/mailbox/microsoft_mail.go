package mailbox

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type graphAddress struct {
	EmailAddress struct{ Name, Address string }
}
type graphMessage struct {
	ID, Subject, ConversationID, InternetMessageID, ParentFolderID string
	ReceivedDateTime                                               time.Time
	From                                                           graphAddress
	ToRecipients, CCRecipients, ReplyTo                            []graphAddress
	IsRead, IsDraft                                                bool
	Flag                                                           struct{ FlagStatus string }
	InternetMessageHeaders                                         []struct{ Name, Value string }
}

const graphFields = "id,subject,conversationId,internetMessageId,parentFolderId,receivedDateTime,from,toRecipients,ccRecipients,replyTo,isRead,isDraft,flag,internetMessageHeaders"

func graphAddresses(list []graphAddress) string {
	var out []string
	for _, a := range list {
		out = append(out, (&mail.Address{Name: Clean(a.EmailAddress.Name), Address: Clean(a.EmailAddress.Address)}).String())
	}
	return strings.Join(out, ", ")
}
func (g *Microsoft) message(raw graphMessage) (Message, error) {
	if raw.ID == "" {
		return Message{}, fmt.Errorf("Microsoft returned a message without an ID")
	}
	uid, err := g.intern("messages", raw.ID)
	if err != nil {
		return Message{}, err
	}
	m := Message{RemoteID: raw.ID, ThreadID: raw.ConversationID, UID: uid, Validity: g.validity, Subject: Clean(raw.Subject), From: Clean(raw.From.EmailAddress.Name), Address: Clean(raw.From.EmailAddress.Address), To: graphAddresses(raw.ToRecipients), CC: graphAddresses(raw.CCRecipients), ReplyTo: graphAddresses(raw.ReplyTo), MessageID: Clean(raw.InternetMessageID), Date: raw.ReceivedDateTime, Unread: !raw.IsRead, IsDraft: raw.IsDraft, Starred: raw.Flag.FlagStatus == "flagged", ReplyHeadersKnown: true}
	if m.From == "" {
		m.From = m.Address
	}
	for _, h := range raw.InternetMessageHeaders {
		switch strings.ToLower(h.Name) {
		case "in-reply-to":
			m.InReplyTo = Clean(h.Value)
		case "references":
			m.References = Clean(h.Value)
		}
	}
	return m, nil
}

type graphFolder struct {
	ID, DisplayName                  string
	ChildFolderCount, TotalItemCount int
}

func (g *Microsoft) Folders() ([]Folder, error) {
	roles := map[string]string{}
	names := map[string]string{}
	for _, spec := range []struct{ key, name, role string }{{"inbox", "Inbox", "inbox"}, {"sentitems", "Sent", "sent"}, {"drafts", "Drafts", "drafts"}, {"deleteditems", "Trash", "trash"}, {"junkemail", "Spam", "spam"}, {"archive", "Archive", "all"}} {
		var f graphFolder
		if err := g.json("GET", "/me/mailFolders/"+spec.key+"?$select=id,displayName", nil, &f); err != nil {
			var apiErr *graphAPIError
			if spec.key == "archive" && errors.As(err, &apiErr) && apiErr.status == 404 {
				continue
			}
			return nil, err
		}
		roles[f.ID] = spec.role
		names[f.ID] = spec.name
	}
	var folders []Folder
	queue := []string{"/me/mailFolders?$top=100&$select=id,displayName,childFolderCount"}
	seen := map[string]bool{}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		var page struct {
			Value []graphFolder
			Next  string `json:"@odata.nextLink"`
		}
		if err := g.json("GET", path, nil, &page); err != nil {
			return nil, err
		}
		for _, f := range page.Value {
			if seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			if len(seen) > 2000 {
				return nil, fmt.Errorf("Microsoft mailbox has too many folders")
			}
			role := roles[f.ID]
			name := names[f.ID]
			if role == "" {
				role = "folder"
				name = Clean(f.DisplayName)
			}
			folders = append(folders, Folder{Name: name, Path: f.ID, Role: role})
			if f.ChildFolderCount > 0 {
				queue = append(queue, "/me/mailFolders/"+url.PathEscape(f.ID)+"/childFolders?$top=100&$select=id,displayName,childFolderCount")
			}
		}
		if page.Next != "" {
			queue = append(queue, page.Next)
		}
	}
	folders = append(folders, Folder{"Starred", "graph:starred", "starred"}, Folder{"All folders", "graph:all", "aggregate"})
	rank := map[string]int{"inbox": 0, "starred": 1, "sent": 2, "drafts": 3, "all": 4, "aggregate": 5, "folder": 6, "spam": 7, "trash": 8}
	sort.SliceStable(folders, func(i, j int) bool {
		if rank[folders[i].Role] != rank[folders[j].Role] {
			return rank[folders[i].Role] < rank[folders[j].Role]
		}
		return folders[i].Name < folders[j].Name
	})
	return folders, nil
}
func graphQuery(query string) (search, filter string, err error) {
	q := strings.TrimSpace(query)
	switch q {
	case "":
		return "", "", nil
	case "is:unread":
		return "", "isRead eq false", nil
	case "is:read":
		return "", "isRead eq true", nil
	case "is:starred":
		return "", "flag/flagStatus eq 'flagged'", nil
	}
	// Outlook's KQL supports ordinary text and these common Gmail-style filters.
	// Reject unsupported Gmail operators rather than silently search their spelling.
	for _, word := range strings.Fields(q) {
		if colon := strings.IndexByte(word, ':'); colon >= 0 {
			key := strings.TrimPrefix(word[:colon], "-")
			switch key {
			case "from", "to", "cc", "bcc", "subject", "body", "hasattachment", "received", "sent", "size", "importance":
			case "has":
				if word != "has:attachment" {
					return "", "", fmt.Errorf("Outlook supports has:attachment")
				}
			default:
				return "", "", fmt.Errorf("Outlook does not support %s: here; use from:, to:, subject:, has:attachment or a standalone is:unread", key)
			}
		}
	}
	q = strings.ReplaceAll(q, "has:attachment", "hasattachment:true")
	return strconv.Quote(q), "", nil
}
func (g *Microsoft) List(folder, query string, limit int) (Page, error) {
	return g.ListPage(folder, query, 0, 0, limit)
}
func (g *Microsoft) ListPageBackground(folder, query string, before, validity uint32, limit int) (Page, error) {
	return g.ListPage(folder, query, before, validity, limit)
}
func (g *Microsoft) ListPage(folder, query string, before, validity uint32, limit int) (Page, error) {
	scope := "list\x00" + folder + "\x00" + query
	path := "/me/mailFolders/" + url.PathEscape(folder) + "/messages"
	if folder == "graph:all" || folder == "graph:starred" {
		path = "/me/messages"
	}
	if before != 0 {
		var err error
		path, err = g.cursor(scope, before, validity)
		if err != nil {
			return Page{}, err
		}
	} else {
		search, filter, err := graphQuery(query)
		if err != nil {
			return Page{}, err
		}
		if folder == "graph:starred" {
			if filter != "" {
				filter = "(" + filter + ") and "
			}
			filter += "flag/flagStatus eq 'flagged'"
		}
		if search != "" && filter != "" {
			return Page{}, fmt.Errorf("Outlook text search is unavailable inside Starred; search All folders instead")
		}
		values := url.Values{"$top": {strconv.Itoa(max(1, min(limit, 1000)))}, "$select": {graphFields}, "$count": {"true"}}
		if search != "" {
			values.Set("$search", search)
		} else {
			// With $filter, Outlook requires ordered fields to lead the filter too.
			values.Set("$orderby", "receivedDateTime desc")
			if filter != "" {
				values.Set("$filter", "receivedDateTime ge 0001-01-01T00:00:00Z and ("+filter+")")
			}
		}
		path += "?" + values.Encode()
	}
	var result struct {
		Value []graphMessage
		Next  string `json:"@odata.nextLink"`
		Count *int   `json:"@odata.count"`
	}
	if err := g.json("GET", path, nil, &result); err != nil {
		return Page{}, err
	}
	page := Page{Validity: g.validity, Total: len(result.Value)}
	if result.Count != nil {
		page.Total = *result.Count
	}
	for _, raw := range result.Value {
		m, err := g.message(raw)
		if err != nil {
			return Page{}, err
		}
		page.Messages = append(page.Messages, m)
	}
	var err error
	page.NextBefore, err = g.saveCursor(scope, result.Next)
	return page, err
}
func (g *Microsoft) Read(_ string, msg Message) (Letter, error) {
	if msg.RemoteID == "" {
		return Letter{}, fmt.Errorf("Microsoft message identity is missing; refresh the mailbox")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	data, err := g.request(ctx, "GET", "/me/messages/"+url.PathEscape(msg.RemoteID)+"/$value", "", nil)
	if err != nil {
		return Letter{}, err
	}
	return Parse(strings.NewReader(string(data)), msg)
}
func (g *Microsoft) Thread(_, id string, before, validity uint32) (Thread, error) {
	scope := "thread\x00" + id
	values := url.Values{"$filter": {"conversationId eq '" + strings.ReplaceAll(id, "'", "''") + "'"}, "$select": {graphFields}, "$top": {"100"}}
	path := "/me/messages?" + values.Encode()
	if before != 0 {
		var err error
		path, err = g.cursor(scope, before, validity)
		if err != nil {
			return Thread{}, err
		}
	}
	var result struct {
		Value []graphMessage
		Next  string `json:"@odata.nextLink"`
	}
	if err := g.json("GET", path, nil, &result); err != nil {
		return Thread{}, err
	}
	t := Thread{Validity: g.validity, Total: len(result.Value)}
	for _, raw := range result.Value {
		m, err := g.message(raw)
		if err != nil {
			return Thread{}, err
		}
		t.Entries = append(t.Entries, ThreadEntry{Folder: raw.ParentFolderID, Message: m})
	}
	sort.Slice(t.Entries, func(i, j int) bool { return t.Entries[i].Date.Before(t.Entries[j].Date) })
	var err error
	t.NextBefore, err = g.saveCursor(scope, result.Next)
	return t, err
}
