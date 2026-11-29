package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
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
		name, address := Clean(a.EmailAddress.Name), Clean(a.EmailAddress.Address)
		if strings.EqualFold(name, address) {
			// Outlook names a recipient saved without a name by its address.
			name = ""
		}
		out = append(out, (&mail.Address{Name: name, Address: address}).String())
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
	return g.buildMessage(raw, uid), nil
}

func (g *Microsoft) buildMessage(raw graphMessage, uid uint32) Message {
	m := Message{
		RemoteID:          raw.ID,
		ThreadID:          raw.ConversationID,
		UID:               uid,
		Validity:          g.validity,
		Subject:           Clean(raw.Subject),
		From:              Clean(raw.From.EmailAddress.Name),
		Address:           Clean(raw.From.EmailAddress.Address),
		To:                graphAddresses(raw.ToRecipients),
		CC:                graphAddresses(raw.CCRecipients),
		ReplyTo:           graphAddresses(raw.ReplyTo),
		MessageID:         Clean(raw.InternetMessageID),
		Date:              raw.ReceivedDateTime,
		Unread:            !raw.IsRead,
		IsDraft:           raw.IsDraft,
		Starred:           raw.Flag.FlagStatus == "flagged",
		ReplyHeadersKnown: true,
	}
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
	return m
}

func (g *Microsoft) messagesBatch(raws []graphMessage, scope, next string) ([]Message, uint32, error) {
	ids := make([]string, len(raws))
	for i, raw := range raws {
		if raw.ID == "" {
			return nil, 0, fmt.Errorf("Microsoft returned a message without an ID")
		}
		ids[i] = raw.ID
	}
	uids, nextBefore, err := g.internMessagesAndCursor(ids, scope, next)
	if err != nil {
		return nil, 0, err
	}
	msgs := make([]Message, len(raws))
	for i, raw := range raws {
		msgs[i] = g.buildMessage(raw, uids[i])
	}
	return msgs, nextBefore, nil
}

type graphFolder struct {
	ID, DisplayName  string
	ChildFolderCount int
	UnreadItemCount  *uint32
}

// Graph addresses these folders by a stable name; every other folder only by
// its opaque ID.
var graphWellKnownFolders = []struct {
	key, name string
	role      FolderRole
}{
	{"inbox", "Inbox", FolderInbox},
	{"sentitems", "Sent", FolderSent},
	{"drafts", "Drafts", FolderDrafts},
	{"deleteditems", "Trash", FolderTrash},
	{"junkemail", "Spam", FolderSpam},
	{"archive", "Archive", FolderAll},
}

func graphWellKnownFolder(name string) bool {
	for _, spec := range graphWellKnownFolders {
		if spec.key == name {
			return true
		}
	}
	return false
}

// wellKnownFolders maps each well-known folder's ID to its fixed name and role.
// Graph answers a request about a quarter of a second after it is sent, so
// the lookups travel in one JSON batch. If Graph refuses the batch, or any
// lookup in it fails, each folder is asked for by itself as before, which
// reports the failure the usual way.
func (g *Microsoft) wellKnownFolders() (map[string]Folder, error) {
	if known, ok := g.wellKnownFoldersBatch(); ok {
		return known, nil
	}
	known := map[string]Folder{}
	for _, spec := range graphWellKnownFolders {
		var f graphFolder
		if err := g.json("GET", "/me/mailFolders/"+spec.key+"?$select=id,displayName", nil, &f); err != nil {
			var apiErr *graphAPIError
			if spec.key == "archive" && errors.As(err, &apiErr) && apiErr.status == 404 {
				continue
			}
			return nil, err
		}
		known[f.ID] = Folder{Name: spec.name, Role: spec.role}
	}
	return known, nil
}

// wellKnownFoldersBatch reports false unless every lookup was answered: found,
// or, for the archive a mailbox may lack, not found.
func (g *Microsoft) wellKnownFoldersBatch() (map[string]Folder, bool) {
	type lookup struct {
		ID      string            `json:"id"`
		Method  string            `json:"method"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	lookups := make([]lookup, 0, len(graphWellKnownFolders))
	for _, spec := range graphWellKnownFolders {
		// A batched request does not inherit the batch's headers; without this
		// one its folder ID would not match the IDs the folder walk returns.
		lookups = append(lookups, lookup{spec.key, "GET", "/me/mailFolders/" + spec.key + "?$select=id,displayName", map[string]string{"Prefer": `IdType="ImmutableId"`}})
	}
	var reply struct {
		Responses []struct {
			ID     string      `json:"id"`
			Status int         `json:"status"`
			Body   graphFolder `json:"body"`
		} `json:"responses"`
	}
	if err := g.json("POST", "/$batch", map[string]any{"requests": lookups}, &reply); err != nil {
		return nil, false
	}
	answers := map[string]graphFolder{}
	for _, response := range reply.Responses {
		switch {
		case response.Status == 200 && response.Body.ID != "":
			answers[response.ID] = response.Body
		case response.Status == 404 && response.ID == "archive":
			answers[response.ID] = graphFolder{}
		default:
			return nil, false
		}
	}
	known := map[string]Folder{}
	for _, spec := range graphWellKnownFolders {
		f, answered := answers[spec.key]
		if !answered {
			return nil, false
		}
		if f.ID != "" {
			known[f.ID] = Folder{Name: spec.name, Role: spec.role}
		}
	}
	return known, true
}

// walkFolders reads the mail-folder tree breadth first. visit sees every row
// Graph returns; repeated marks a folder this walk already visited, whose
// children are not listed again. checkContinuations also rejects a request
// path seen before and any walk longer than 4000 requests.
func (g *Microsoft) walkFolders(fields string, checkContinuations bool, visit func(f graphFolder, repeated bool) error) error {
	queue := []string{"/me/mailFolders?$top=100&$select=" + fields}
	seen := map[string]bool{}
	pages := map[string]bool{}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		if checkContinuations {
			if pages[path] || len(pages) >= 4000 {
				return fmt.Errorf("Microsoft returned an invalid folder continuation")
			}
			pages[path] = true
		}
		var page struct {
			Value []graphFolder
			Next  string `json:"@odata.nextLink"`
		}
		if err := g.json("GET", path, nil, &page); err != nil {
			return err
		}
		for _, f := range page.Value {
			repeated := seen[f.ID]
			if err := visit(f, repeated); err != nil {
				return err
			}
			if repeated {
				continue
			}
			seen[f.ID] = true
			if len(seen) > 2000 {
				return fmt.Errorf("Microsoft mailbox has too many folders")
			}
			if f.ChildFolderCount > 0 {
				queue = append(queue, "/me/mailFolders/"+url.PathEscape(f.ID)+"/childFolders?$top=100&$select="+fields)
			}
		}
		if page.Next != "" {
			queue = append(queue, page.Next)
		}
	}
	return nil
}

func (g *Microsoft) Folders() ([]Folder, error) {
	// The well-known lookups and the folder walk need nothing from each
	// other, so they run side by side.
	type lookedUp struct {
		known map[string]Folder
		err   error
	}
	lookup := make(chan lookedUp, 1)
	go func() {
		known, err := g.wellKnownFolders()
		lookup <- lookedUp{known, err}
	}()
	var walked []graphFolder
	walkErr := g.walkFolders("id,displayName,childFolderCount", true, func(f graphFolder, repeated bool) error {
		if !repeated {
			walked = append(walked, f)
		}
		return nil
	})
	wellKnown := <-lookup
	if wellKnown.err != nil {
		return nil, wellKnown.err
	}
	if walkErr != nil {
		return nil, walkErr
	}
	folders := make([]Folder, 0, len(walked)+2)
	for _, f := range walked {
		folder, ok := wellKnown.known[f.ID]
		if !ok {
			folder = Folder{Name: Clean(f.DisplayName), Role: FolderRegular}
		}
		folder.Path = f.ID
		folders = append(folders, folder)
	}
	folders = append(folders, Folder{"Starred", "graph:starred", FolderStarred}, Folder{"All folders", "graph:all", FolderAggregate})
	rank := map[FolderRole]int{FolderInbox: 0, FolderStarred: 1, FolderSent: 2, FolderDrafts: 3, FolderAll: 4, FolderAggregate: 5, FolderRegular: 6, FolderSpam: 7, FolderTrash: 8}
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
	return g.ListPage(context.Background(), folder, query, 0, 0, limit)
}

func (g *Microsoft) ListPageBackground(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	return g.ListPage(ctx, folder, query, before, validity, limit)
}

// ValidateMicrosoftSearch reports unsupported Outlook query/scope combinations
// without making a request. Keep pre-submit feedback identical to ListPage.
func ValidateMicrosoftSearch(folder, query string) error {
	_, _, err := graphSearchParts(folder, query)
	return err
}

func graphSearchParts(folder, query string) (string, string, error) {
	search, filter, err := graphQuery(query)
	if err != nil {
		return "", "", err
	}
	if folder == "graph:starred" {
		if filter != "" {
			filter = "(" + filter + ") and "
		}
		filter += "flag/flagStatus eq 'flagged'"
	}
	if search != "" && filter != "" {
		return "", "", fmt.Errorf("Outlook text search is unavailable inside Starred; search All folders instead")
	}
	return search, filter, nil
}

// graphListPath builds a listing's first request. Later pages replay the
// nextLink Graph returned, which already carries these parameters.
func graphListPath(folder, query string, limit int) (string, error) {
	search, filter, err := graphSearchParts(folder, query)
	if err != nil {
		return "", err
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
	path := "/me/mailFolders/" + url.PathEscape(folder) + "/messages"
	if folder == "graph:all" || folder == "graph:starred" {
		path = "/me/messages"
	}
	return path + "?" + values.Encode(), nil
}

func (g *Microsoft) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	scope := "list\x00" + folder + "\x00" + query
	var path string
	var err error
	if before != 0 {
		path, err = g.cursor(scope, before, validity)
	} else {
		path, err = graphListPath(folder, query, limit)
	}
	if err != nil {
		return Page{}, err
	}
	var result struct {
		Value []graphMessage
		Next  string `json:"@odata.nextLink"`
		Count *int   `json:"@odata.count"`
	}
	data, err := g.callContext(ctx, "GET", path, "application/json", nil)
	if err == nil {
		err = json.Unmarshal(data, &result)
	}
	if err != nil {
		if ctx.Err() != nil {
			return Page{}, ctx.Err()
		}
		return Page{}, err
	}
	page := Page{Validity: g.validity, Total: len(result.Value)}
	if result.Count != nil {
		page.Total = *result.Count
	}
	page.Messages, page.NextBefore, err = g.messagesBatch(result.Value, scope, result.Next)
	return page, err
}

func (g *Microsoft) Read(ctx context.Context, _ string, msg Message) (Letter, error) {
	path, err := graphMessagePath(msg)
	if err != nil {
		return Letter{}, err
	}
	data, err := g.callContext(ctx, "GET", path+"/$value", "", nil)
	if err != nil {
		if ctx.Err() != nil {
			return Letter{}, ctx.Err()
		}
		return Letter{}, err
	}
	return Parse(bytes.NewReader(data), msg)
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
	msgs, nextBefore, err := g.messagesBatch(result.Value, scope, result.Next)
	if err != nil {
		return Thread{}, err
	}
	t.Entries = make([]ThreadEntry, len(msgs))
	for i, m := range msgs {
		t.Entries[i] = ThreadEntry{Folder: result.Value[i].ParentFolderID, Message: m}
	}
	sort.Slice(t.Entries, func(i, j int) bool { return t.Entries[i].Date.Before(t.Entries[j].Date) })
	t.NextBefore = nextBefore
	return t, nil
}
