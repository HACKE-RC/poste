package mailbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	messagemail "github.com/emersion/go-message/mail"
)

// folderByRole returns the mailbox path for role, using the path remembered
// from the last folder listing so operations do not spend a LIST command, a
// third of a second on Gmail, to find it again.
func (g *Gmail) folderByRole(role FolderRole) (string, error) {
	g.folderMu.Lock()
	var cached string
	switch role {
	case FolderDrafts:
		cached = g.drafts
	case FolderSent:
		cached = g.sent
	}
	g.folderMu.Unlock()
	if cached != "" {
		return cached, nil
	}
	folders, err := g.Folders()
	if err != nil {
		return "", err
	}
	for _, f := range folders {
		if f.Role == role {
			return f.Path, nil
		}
	}
	return "", nil
}

func (g *Gmail) draftFolder() (string, error) {
	drafts, err := g.folderByRole(FolderDrafts)
	if err != nil || drafts != "" {
		return drafts, err
	}
	if g.Server.IMAPHost != "" {
		return "", fmt.Errorf("%s has no Drafts folder over IMAP", g.server().Name)
	}
	return "", fmt.Errorf("Gmail Drafts folder is unavailable; enable it in IMAP settings")
}

// gmailDraftFetchEach decodes every requested Drafts-mailbox message in one
// UID FETCH; a round trip per draft makes large Drafts folders unusable.
func gmailDraftFetchEach(c *client.Client, folder string, set *imap.SeqSet, full bool, each func(uint32, RemoteDraft, error)) error {
	box, err := selectMailbox(c, folder, false)
	if err != nil {
		return err
	}
	section := &imap.BodySectionName{Peek: true}
	if full {
		section.Partial = []int{0, maxMessage + 1}
	} else {
		section.Specifier = imap.HeaderSpecifier
	}
	gmail, err := c.Support("X-GM-EXT-1")
	if err != nil {
		return err
	}
	items := []imap.FetchItem{
		imap.FetchUid,
		imap.FetchFlags,
		imap.FetchEnvelope,
		imap.FetchInternalDate,
		imap.FetchRFC822Size,
		section.FetchItem(),
	}
	if gmail {
		items = append(items, "X-GM-MSGID")
	}
	return uidFetch(c, set, items, func(raw *imap.Message) {
		d, e := gmailDecodeDraft(raw, gmail, folder, box.UidValidity, section, full)
		each(raw.Uid, d, e)
	})
}

func gmailDecodeDraft(raw *imap.Message, gmail bool, folder string, validity uint32, section *imap.BodySectionName, full bool) (RemoteDraft, error) {
	var out RemoteDraft
	provider, id := "gmail", extensionID(raw.Items["X-GM-MSGID"])
	if !gmail {
		// Every saved revision is a new message with a new UID, which the
		// mailbox's UIDVALIDITY keeps from being reused: on servers without
		// Gmail's message IDs, the UID names the revision.
		provider, id = "imap", extensionID(raw.Uid)
	}
	if id == "" {
		return out, fmt.Errorf("Gmail draft identity missing")
	}
	out.Ref = DraftRef{Provider: provider, ID: id, Folder: folder, UID: raw.Uid, Validity: validity, Revision: id}
	out.Updated = raw.InternalDate
	if raw.Size > maxMessage && full {
		return out, fmt.Errorf("draft exceeds 25 MiB; open it in Gmail")
	}
	r := raw.GetBody(section)
	if r == nil {
		return out, fmt.Errorf("Gmail draft body missing")
	}
	limit := int64(maxMessage)
	if !full {
		limit = 256 << 10
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return out, err
	}
	if int64(len(data)) > limit {
		if !full {
			return out, fmt.Errorf("draft header exceeds 256 KiB")
		}
		return out, fmt.Errorf("draft exceeds 25 MiB")
	}
	if full {
		out.Draft, out.Ref.Key, out.Operation, out.Warning, err = decodeDraft(data)
		if err != nil {
			return out, err
		}
	} else {
		header, err := messagemail.CreateReader(bytes.NewReader(data))
		if err != nil {
			return out, err
		}
		header.Close()
		subject, _ := header.Header.Subject()
		out.Ref.Key = header.Header.Get("X-Poste-Draft")
		out.Operation = header.Header.Get("X-Poste-Operation")
		out.Draft = Draft{Subject: Clean(subject), To: Clean(header.Header.Get("To"))}
	}
	if out.Ref.Key == "" {
		out.Ref.Key = provider + "-" + id
	}
	return out, nil
}

func gmailDraftFetch(c *client.Client, folder string, uid uint32, full bool) (RemoteDraft, error) {
	var out RemoteDraft
	var decodeErr error
	found := false
	err := gmailDraftFetchEach(c, folder, uidSet(uid), full, func(got uint32, d RemoteDraft, e error) {
		if got != uid {
			return
		}
		out = d
		if e != nil {
			decodeErr = e
			return
		}
		found = true
	})
	if err != nil {
		return out, err
	}
	if decodeErr != nil {
		return out, decodeErr
	}
	if !found {
		return out, ErrDraftGone
	}
	return out, nil
}

func gmailDraftResolve(c *client.Client, r DraftRef, full bool) (RemoteDraft, error) {
	if r.Provider != "gmail" && r.Provider != "imap" || r.ID == "" || r.Folder == "" {
		return RemoteDraft{}, fmt.Errorf("invalid Gmail draft reference")
	}
	if _, err := strconv.ParseUint(r.ID, 10, 64); err != nil {
		return RemoteDraft{}, fmt.Errorf("invalid Gmail draft ID")
	}
	box, err := selectMailbox(c, r.Folder, false)
	if err != nil {
		return RemoteDraft{}, err
	}
	if box.UidValidity != r.Validity {
		return RemoteDraft{}, ErrDraftConflict
	}
	out, err := gmailDraftFetch(c, r.Folder, r.UID, full)
	if err != nil {
		return out, err
	}
	if out.Ref.ID != r.ID {
		return out, ErrDraftConflict
	}
	return out, nil
}

func (g *Gmail) ListDrafts() ([]RemoteDraft, error) {
	folder, err := g.draftFolder()
	if err != nil {
		return nil, err
	}
	var drafts []RemoteDraft
	err = g.withClient(func(c *client.Client) error {
		if _, e := selectMailbox(c, folder, false); e != nil {
			return e
		}
		// Gmail's web UI does not always set \Draft; folder membership is the
		// provider's own definition of a draft.
		criteria := imap.NewSearchCriteria()
		criteria.WithoutFlags = []string{imap.DeletedFlag}
		uids, e := c.UidSearch(criteria)
		if e != nil {
			return e
		}
		if len(uids) == 0 {
			return nil
		}
		slices.Sort(uids)
		if len(uids) > maxListedDrafts {
			uids = uids[len(uids)-maxListedDrafts:]
		}
		set := new(imap.SeqSet)
		set.AddNum(uids...)
		var decodeErr error
		e = gmailDraftFetchEach(c, folder, set, false, func(_ uint32, d RemoteDraft, e error) {
			if e != nil {
				decodeErr = errors.Join(decodeErr, e)
				return
			}
			drafts = append(drafts, d)
		})
		if e != nil {
			return e
		}
		return decodeErr
	})
	return drafts, err
}

func (g *Gmail) LoadDraft(r DraftRef) (RemoteDraft, error) {
	var out RemoteDraft
	err := g.withClient(func(c *client.Client) error {
		var e error
		out, e = gmailDraftResolve(c, r, true)
		return e
	})
	return out, err
}

func gmailDraftOperation(c *client.Client, folder, operation string) (RemoteDraft, error) {
	criteria := imap.NewSearchCriteria()
	criteria.Header.Add("X-Poste-Operation", operation)
	criteria.WithoutFlags = []string{imap.DeletedFlag}
	uids, err := c.UidSearch(criteria)
	if err != nil {
		return RemoteDraft{}, err
	}
	if len(uids) == 0 {
		return RemoteDraft{}, ErrDraftGone
	}
	if len(uids) != 1 {
		return RemoteDraft{}, ErrDraftConflict
	}
	out, err := gmailDraftFetch(c, folder, uids[0], true)
	if err == nil && out.Operation != operation {
		err = ErrDraftConflict
	}
	return out, err
}

func gmailDeleteDraft(c *client.Client, r DraftRef) error {
	out, err := gmailDraftResolve(c, r, false)
	if errors.Is(err, ErrDraftGone) {
		return nil
	}
	if err != nil {
		return err
	}
	if draftRevisionChanged(r, out) {
		return ErrDraftConflict
	}
	supported, err := c.Support("UIDPLUS")
	if err != nil {
		return err
	}
	if !supported {
		return fmt.Errorf("Gmail draft cleanup requires UIDPLUS; no messages were expunged")
	}
	if err = c.UidStore(uidSet(out.Ref.UID), imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.DeletedFlag}, nil); err != nil {
		return err
	}
	status, err := c.Execute(&imap.Command{Name: "UID EXPUNGE", Arguments: []interface{}{uidSet(out.Ref.UID)}}, nil)
	if err != nil {
		return err
	}
	return status.Err()
}

func (g *Gmail) SaveDraft(w DraftWrite) (RemoteDraft, error) {
	if !validDraftToken(w.Key) || !validDraftToken(w.Operation) {
		return RemoteDraft{}, fmt.Errorf("invalid draft operation")
	}
	if w.Ref.ID != "" && w.Ref.Provider != "gmail" && w.Ref.Provider != "imap" {
		return RemoteDraft{}, fmt.Errorf("invalid Gmail draft provider")
	}
	folder := w.Ref.Folder
	if folder == "" {
		var err error
		folder, err = g.draftFolder()
		if err != nil {
			return RemoteDraft{}, err
		}
	}
	var out RemoteDraft
	err := g.withClient(func(c *client.Client) error {
		defer g.listings.invalidateSearches()
		if _, e := selectMailbox(c, folder, false); e != nil {
			return e
		}
		found, e := gmailDraftOperation(c, folder, w.Operation)
		if e == nil {
			out, e = gmailConfirmDraft(c, found, w)
			return e
		}
		if !errors.Is(e, ErrDraftGone) {
			return e
		}
		if w.Retry {
			return fmt.Errorf("%w: %w", ErrDraftUncertain, ErrDraftOperationMissing)
		}
		out, e = g.appendDraft(c, folder, w)
		return e
	})
	return out, err
}

// gmailConfirmDraft settles a write whose operation the mailbox already holds:
// an earlier attempt landed, so nothing is appended again.
func gmailConfirmDraft(c *client.Client, found RemoteDraft, w DraftWrite) (RemoteDraft, error) {
	if found.Ref.Key != w.Key {
		return RemoteDraft{}, ErrDraftConflict
	}
	if !sameRemoteDraft(found.Draft, w.Draft) {
		return found, ErrDraftConflict
	}
	if w.Ref.ID != "" && w.Ref.ID != found.Ref.ID {
		return found, gmailDeleteDraft(c, w.Ref)
	}
	return found, nil
}

// gmailCheckReplaceable refuses a copy-on-write replacement unless the old
// copy is still the revision that was edited and can be expunged by UID.
func gmailCheckReplaceable(c *client.Client, r DraftRef) error {
	old, err := gmailDraftResolve(c, r, false)
	if errors.Is(err, ErrDraftGone) {
		return ErrDraftConflict
	}
	if err != nil {
		return err
	}
	if draftRevisionChanged(r, old) {
		return ErrDraftConflict
	}
	ok, err := c.Support("UIDPLUS")
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Gmail draft replacements require UIDPLUS")
	}
	return nil
}

func (g *Gmail) appendDraft(c *client.Client, folder string, w DraftWrite) (RemoteDraft, error) {
	if w.Ref.ID != "" {
		if err := gmailCheckReplaceable(c, w.Ref); err != nil {
			return RemoteDraft{}, err
		}
	}
	data, err := EncodeDraft(g.Email, w.Draft, w.Key, w.Operation)
	if err != nil {
		return RemoteDraft{}, err
	}
	if err = c.Append(folder, []string{imap.DraftFlag, imap.SeenFlag}, time.Now(), bytes.NewReader(data)); err != nil {
		return RemoteDraft{}, fmt.Errorf("%w: %v", ErrDraftUncertain, err)
	}
	out, err := gmailDraftOperation(c, folder, w.Operation)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrDraftUncertain, err)
	}
	if !sameRemoteDraft(out.Draft, w.Draft) {
		return out, ErrDraftConflict
	}
	if w.Ref.ID != "" {
		return out, gmailDeleteDraft(c, w.Ref)
	}
	return out, nil
}

func (g *Gmail) DeleteDraft(r DraftRef) error {
	return g.withClient(func(c *client.Client) error {
		defer g.listings.invalidateSearches()
		return gmailDeleteDraft(c, r)
	})
}
