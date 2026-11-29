package mailbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
)

type graphDraftMatchKey struct{}
type graphDraftTextKey struct{}

const graphDraftProperty = "String {5bd33a42-d0ab-42ae-934a-2fd00d1b8908} Name PosteDraft"
const graphOperationProperty = "String {5bd33a42-d0ab-42ae-934a-2fd00d1b8908} Name PosteOperation"

// MAPI PidTagInReplyToId, where a Graph draft keeps its In-Reply-To.
const graphInReplyToProperty = "String 0x1042"
const graphDraftSelect = "id,changeKey,isDraft,subject,body,toRecipients,ccRecipients,bccRecipients,replyTo,lastModifiedDateTime,internetMessageHeaders"

type graphDraftMessage struct {
	ID, ChangeKey, Subject                             string
	ETag                                               string `json:"@odata.etag"`
	IsDraft                                            bool
	Body                                               struct{ ContentType, Content string }
	ToRecipients, CCRecipients, BCCRecipients, ReplyTo []graphAddress
	LastModifiedDateTime                               time.Time
	InternetMessageHeaders                             []struct{ Name, Value string }
	SingleValueExtendedProperties                      []struct{ ID, Value string }
}

func graphDraftQuery() url.Values {
	properties := "id eq '" + graphDraftProperty + "' or id eq '" + graphOperationProperty + "' or id eq '" + graphInReplyToProperty + "'"
	return url.Values{
		"$select": {graphDraftSelect},
		"$expand": {"singleValueExtendedProperties($filter=" + properties + ")"},
	}
}

func (g *Microsoft) draftJSON(path string, out any) error {
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), graphDraftTextKey{}, true), graphTimeout)
	defer cancel()
	data, err := g.request(ctx, http.MethodGet, path, "application/json", nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func (v graphDraftMessage) remote() RemoteDraft {
	key, op := "", ""
	for _, p := range v.SingleValueExtendedProperties {
		if p.ID == graphDraftProperty {
			key = p.Value
		}
		if p.ID == graphOperationProperty {
			op = p.Value
		}
	}
	if key == "" {
		hash := sha256.Sum256([]byte(v.ID))
		key = "graph-" + hex.EncodeToString(hash[:16])
	}
	revision := v.ETag
	if revision == "" && v.ChangeKey != "" {
		revision = "W/\"" + v.ChangeKey + "\""
	}
	d := Draft{
		To:      graphAddresses(v.ToRecipients),
		CC:      graphAddresses(v.CCRecipients),
		BCC:     graphAddresses(v.BCCRecipients),
		ReplyTo: graphAddresses(v.ReplyTo),
		Subject: Clean(v.Subject),
		Body:    v.Body.Content,
	}
	warning := ""
	if strings.EqualFold(v.Body.ContentType, "html") {
		d.Body = htmlText(d.Body)
		warning = htmlDraftWarning
	} else {
		d.Body = Clean(d.Body)
	}
	for _, h := range v.InternetMessageHeaders {
		if strings.EqualFold(h.Name, "In-Reply-To") {
			d.InReplyTo = Clean(h.Value)
		}
	}
	if d.InReplyTo == "" {
		for _, p := range v.SingleValueExtendedProperties {
			if p.ID == graphInReplyToProperty {
				d.InReplyTo = Clean(p.Value)
			}
		}
	}
	return RemoteDraft{
		Ref:       DraftRef{Provider: "microsoft", ID: v.ID, Folder: "drafts", Key: key, Revision: revision},
		Draft:     d,
		Updated:   v.LastModifiedDateTime,
		Operation: op,
		Warning:   warning,
	}
}

func graphDraftError(err error) error {
	var api *graphAPIError
	if errors.As(err, &api) {
		if api.status == 404 {
			return ErrDraftGone
		}
		if api.status == 412 {
			return ErrDraftConflict
		}
	}
	return err
}

const (
	maxDraftPages       = 200
	maxListedDrafts     = 5000
	maxDraftAttachments = 256
)

func (g *Microsoft) ListDrafts() ([]RemoteDraft, error) {
	q := graphDraftQuery()
	q.Set("$top", "100")
	q.Set("$filter", "isDraft eq true")
	next := "/me/mailFolders/drafts/messages?" + q.Encode()
	var out []RemoteDraft
	seen := map[string]bool{}
	for next != "" {
		if seen[next] || len(seen) >= maxDraftPages {
			return nil, fmt.Errorf("Microsoft repeated a draft page")
		}
		seen[next] = true
		var page struct {
			Value []graphDraftMessage
			Next  string `json:"@odata.nextLink"`
		}
		if err := g.draftJSON(next, &page); err != nil {
			return nil, err
		}
		for _, v := range page.Value {
			if v.IsDraft {
				out = append(out, v.remote())
				if len(out) >= maxListedDrafts {
					return out, nil
				}
			}
		}
		next = page.Next
	}
	return out, nil
}

func (g *Microsoft) draftRevision(r DraftRef) (RemoteDraft, error) {
	if r.Provider != "microsoft" || r.ID == "" {
		return RemoteDraft{}, fmt.Errorf("invalid Microsoft draft reference")
	}
	var raw graphDraftMessage
	err := g.draftJSON("/me/mailFolders/drafts/messages/"+url.PathEscape(r.ID)+"?$select=id,changeKey,isDraft", &raw)
	if err != nil {
		return RemoteDraft{}, graphDraftError(err)
	}
	if !raw.IsDraft || raw.ID != r.ID {
		return RemoteDraft{}, ErrDraftGone
	}
	return raw.remote(), nil
}

func (g *Microsoft) draftMetadata(r DraftRef) (RemoteDraft, error) {
	if r.Provider != "microsoft" || r.ID == "" {
		return RemoteDraft{}, fmt.Errorf("invalid Microsoft draft reference")
	}
	var raw graphDraftMessage
	err := g.draftJSON("/me/mailFolders/drafts/messages/"+url.PathEscape(r.ID)+"?"+graphDraftQuery().Encode(), &raw)
	if err != nil {
		return RemoteDraft{}, graphDraftError(err)
	}
	if !raw.IsDraft || raw.ID != r.ID {
		return RemoteDraft{}, ErrDraftGone
	}
	return raw.remote(), nil
}

func (g *Microsoft) readDraftAttachments(id string) ([]Attachment, error) {
	var attachments []Attachment
	// contentId belongs to fileAttachment, not to the attachment type this
	// collection lists; Graph refuses it in $select (400) unless cast.
	next := "/me/messages/" + url.PathEscape(id) + "/attachments?$select=id,name,contentType,size,microsoft.graph.fileAttachment/contentId&$top=100"
	seen := map[string]bool{}
	total := 0
	for next != "" {
		if seen[next] || len(seen) >= maxDraftPages {
			return nil, fmt.Errorf("Microsoft repeated attachment page")
		}
		seen[next] = true
		var page struct {
			Value []struct {
				Type                             string `json:"@odata.type"`
				ID, Name, ContentType, ContentID string
				Size                             int
			}
			Next string `json:"@odata.nextLink"`
		}
		if err := g.json(http.MethodGet, next, nil, &page); err != nil {
			return nil, err
		}
		for _, a := range page.Value {
			if len(attachments) >= maxDraftAttachments {
				return nil, fmt.Errorf("draft has too many attachments; open it in Outlook")
			}
			if a.Type != "#microsoft.graph.fileAttachment" {
				return nil, fmt.Errorf("draft contains an attached Outlook item or cloud reference; open it in Outlook to preserve it")
			}
			if a.ID == "" || a.Size < 0 || a.Size > maxMessage-total {
				return nil, fmt.Errorf("draft attachments exceed 25 MiB or have invalid metadata; open it in Outlook")
			}
			data, err := g.call(http.MethodGet, "/me/messages/"+url.PathEscape(id)+"/attachments/"+url.PathEscape(a.ID)+"/$value", "", nil)
			if err != nil {
				return nil, err
			}
			total += len(data)
			if total > maxMessage {
				return nil, fmt.Errorf("draft attachments exceed 25 MiB; open it in Outlook")
			}
			attachments = append(attachments, Attachment{Name: Clean(a.Name), ContentType: a.ContentType, ContentID: strings.Trim(a.ContentID, "<> "), Data: data})
		}
		next = page.Next
	}
	return attachments, nil
}

func (g *Microsoft) LoadDraft(r DraftRef) (RemoteDraft, error) {
	out, err := g.draftMetadata(r)
	if err != nil {
		return out, err
	}
	out.Draft.Attachments, err = g.readDraftAttachments(r.ID)
	if err != nil {
		return out, err
	}
	// Attachment reads are separate requests. Refuse a torn content snapshot.
	current, err := g.draftRevision(r)
	if err != nil {
		return out, err
	}
	if current.Ref.Revision != out.Ref.Revision {
		return out, ErrDraftConflict
	}
	return out, nil
}

func (g *Microsoft) DeleteDraft(r DraftRef) error {
	current, err := g.draftRevision(r)
	if errors.Is(err, ErrDraftGone) {
		return nil
	}
	if err != nil {
		return err
	}
	if draftRevisionChanged(r, current) {
		return ErrDraftConflict
	}
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), graphDraftMatchKey{}, r.Revision), graphTimeout)
	defer cancel()
	_, err = g.request(ctx, http.MethodDelete, "/me/mailFolders/drafts/messages/"+url.PathEscape(r.ID), "", nil)
	err = graphDraftError(err)
	if errors.Is(err, ErrDraftGone) {
		return nil
	}
	return err
}

func (g *Microsoft) findDraftOperation(operation string) (RemoteDraft, error) {
	q := graphDraftQuery()
	q.Set("$filter", "isDraft eq true and singleValueExtendedProperties/Any(ep: ep/id eq '"+graphOperationProperty+"' and ep/value eq '"+operation+"')")
	var page struct {
		Value []graphDraftMessage
		Next  string `json:"@odata.nextLink"`
	}
	if err := g.draftJSON("/me/mailFolders/drafts/messages?"+q.Encode(), &page); err != nil {
		return RemoteDraft{}, err
	}
	if len(page.Value) == 0 {
		return RemoteDraft{}, ErrDraftGone
	}
	if len(page.Value) != 1 || page.Next != "" {
		return RemoteDraft{}, ErrDraftConflict
	}
	return page.Value[0].remote(), nil
}

func draftGraphRecipients(value string) ([]map[string]any, error) {
	out := []map[string]any{}
	if strings.TrimSpace(value) == "" {
		return out, nil
	}
	addresses, err := mail.ParseAddressList(value)
	if err != nil {
		return nil, fmt.Errorf("finish recipient addresses before synchronizing draft")
	}
	for _, a := range addresses {
		out = append(out, map[string]any{"emailAddress": map[string]string{"name": a.Name, "address": a.Address}})
	}
	return out, nil
}

func (g *Microsoft) SaveDraft(w DraftWrite) (RemoteDraft, error) {
	if !validDraftToken(w.Key) || !validDraftToken(w.Operation) {
		return RemoteDraft{}, fmt.Errorf("invalid draft operation")
	}
	found, err := g.findDraftOperation(w.Operation)
	if err == nil {
		return g.confirmDraft(found, w)
	}
	if !errors.Is(err, ErrDraftGone) {
		return RemoteDraft{}, err
	}
	if w.Retry {
		return RemoteDraft{}, fmt.Errorf("%w: %w", ErrDraftUncertain, ErrDraftOperationMissing)
	}
	return g.createDraft(w)
}

// confirmDraft settles a write whose operation Outlook already holds.
func (g *Microsoft) confirmDraft(found RemoteDraft, w DraftWrite) (RemoteDraft, error) {
	if found.Ref.Key != w.Key {
		return found, ErrDraftConflict
	}
	loaded, err := g.LoadDraft(found.Ref)
	if err != nil {
		return found, err
	}
	// Never repeat an uncertain attachment POST. A complete matching payload
	// is committed; partial uploads stay visible for review rather than duplicate.
	if !sameRemoteDraft(loaded.Draft, w.Draft) {
		return loaded, ErrDraftConflict
	}
	if w.Ref.ID != "" && w.Ref.ID != loaded.Ref.ID {
		if err = g.DeleteDraft(w.Ref); err != nil {
			return loaded, err
		}
	}
	return loaded, nil
}

// checkReplaceable refuses a copy-on-write replacement unless the old copy is
// still the revision that was edited.
func (g *Microsoft) checkReplaceable(r DraftRef) error {
	current, err := g.draftRevision(r)
	if errors.Is(err, ErrDraftGone) {
		return ErrDraftConflict
	}
	if err != nil {
		return err
	}
	if draftRevisionChanged(r, current) {
		return ErrDraftConflict
	}
	return nil
}

func graphDraftBody(w DraftWrite) (map[string]any, error) {
	body := map[string]any{
		"subject": w.Draft.Subject,
		"body":    map[string]string{"contentType": "Text", "content": w.Draft.Body},
	}
	headers := map[string]string{
		"toRecipients":  w.Draft.To,
		"ccRecipients":  w.Draft.CC,
		"bccRecipients": w.Draft.BCC,
		"replyTo":       w.Draft.ReplyTo,
	}
	for name, value := range headers {
		recipients, err := draftGraphRecipients(value)
		if err != nil {
			return nil, err
		}
		body[name] = recipients
	}
	properties := []map[string]string{
		{"id": graphDraftProperty, "value": w.Key},
		{"id": graphOperationProperty, "value": w.Operation},
	}
	if w.Draft.InReplyTo != "" {
		if strings.ContainsAny(w.Draft.InReplyTo, "\r\n\x00") {
			return nil, fmt.Errorf("invalid reply header")
		}
		properties = append(properties, map[string]string{"id": graphInReplyToProperty, "value": w.Draft.InReplyTo})
	}
	body["singleValueExtendedProperties"] = properties
	return body, nil
}

func (g *Microsoft) createDraft(w DraftWrite) (RemoteDraft, error) {
	if err := validateAttachments(w.Draft.Attachments, AttachmentLimitsForProvider("microsoft")); err != nil {
		return RemoteDraft{}, err
	}
	if len(w.Draft.Body) > maxMessage || strings.ContainsAny(w.Draft.Subject, "\r\n\x00") {
		return RemoteDraft{}, fmt.Errorf("draft has an invalid subject or oversized body")
	}
	if w.Ref.ID != "" {
		if err := g.checkReplaceable(w.Ref); err != nil {
			return RemoteDraft{}, err
		}
	}
	body, err := graphDraftBody(w)
	if err != nil {
		return RemoteDraft{}, err
	}
	var created graphDraftMessage
	if err = g.json(http.MethodPost, "/me/messages", body, &created); err != nil {
		var api *graphAPIError
		if errors.As(err, &api) && api.status >= 400 && api.status < 500 {
			return RemoteDraft{}, err
		}
		return RemoteDraft{}, fmt.Errorf("%w: %v", ErrDraftUncertain, err)
	}
	if created.ID == "" {
		return RemoteDraft{}, ErrDraftUncertain
	}
	out := created.remote()
	out.Ref.Key = w.Key
	out.Operation = w.Operation
	if err = g.uploadDraftAttachments(created.ID, w.Draft.Attachments); err != nil {
		return out, fmt.Errorf("%w: %v", ErrDraftUncertain, err)
	}
	out, err = g.LoadDraft(out.Ref)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrDraftUncertain, err)
	}
	if !sameRemoteDraft(out.Draft, w.Draft) {
		return out, ErrDraftConflict
	}
	if w.Ref.ID != "" {
		if err = g.DeleteDraft(w.Ref); err != nil {
			return out, err
		}
	}
	return out, nil
}

func sameAddressList(a, b string) bool {
	if a == b {
		return true
	}
	parse := func(v string) ([]*mail.Address, error) {
		if strings.TrimSpace(v) == "" {
			return nil, nil
		}
		return mail.ParseAddressList(v)
	}
	xs, err := parse(a)
	if err != nil {
		return false
	}
	ys, err := parse(b)
	if err != nil || len(xs) != len(ys) {
		return false
	}
	for i := range xs {
		if xs[i].Name != ys[i].Name || xs[i].Address != ys[i].Address {
			return false
		}
	}
	return true
}

func sameRemoteDraft(a, b Draft) bool {
	// Providers canonicalize header syntax and CRLF. Body whitespace, attachment
	// bytes, parameter values and ordering remain significant.
	for _, pair := range [][2]string{{a.To, b.To}, {a.CC, b.CC}, {a.BCC, b.BCC}, {a.ReplyTo, b.ReplyTo}} {
		if !sameAddressList(pair[0], pair[1]) {
			return false
		}
	}
	a.Body = strings.ReplaceAll(a.Body, "\r\n", "\n")
	b.Body = strings.ReplaceAll(b.Body, "\r\n", "\n")
	if a.Body != b.Body ||
		strings.Trim(a.Subject, " \t") != strings.Trim(b.Subject, " \t") ||
		strings.Trim(a.InReplyTo, "<> ") != strings.Trim(b.InReplyTo, "<> ") ||
		len(a.Attachments) != len(b.Attachments) {
		return false
	}
	mediaType := func(value string) string {
		if value == "" {
			return "application/octet-stream"
		}
		kind, params, err := mime.ParseMediaType(value)
		if err != nil {
			return value
		}
		if charset, ok := params["charset"]; ok {
			params["charset"] = strings.ToLower(charset)
		}
		return mime.FormatMediaType(kind, params)
	}
	for i, x := range a.Attachments {
		y := b.Attachments[i]
		if x.Name != y.Name ||
			mediaType(x.ContentType) != mediaType(y.ContentType) ||
			strings.Trim(x.ContentID, "<> ") != strings.Trim(y.ContentID, "<> ") ||
			!bytes.Equal(x.Data, y.Data) {
			return false
		}
	}
	return true
}
