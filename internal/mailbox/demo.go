package mailbox

import (
	"context"
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed testdata/weekend-guide.pdf
var weekendGuide []byte

type Demo struct {
	extraFolders []Folder
	labels       map[uint32][]string
	mu           sync.Mutex
	letters      map[uint32]Letter
	folders      map[uint32]string
	threads      map[string][]Letter
}

func NewDemo() *Demo {
	d := &Demo{labels: map[uint32][]string{}, letters: map[uint32]Letter{}, folders: map[uint32]string{}, threads: map[string][]Letter{}}
	seeds := [][4]string{
		{"Mira Chen", "A small idea for Friday", "mira@example.com", "Hey,\n\nWhat if we closed the laptops a little earlier this Friday? There’s a tiny bookshop near the station that makes excellent coffee.\n\nNo agenda. Just a walk, a good book, and some time to catch up.\n\nDoes 4:30 work for you?\n\nMira"},
		{"GitHub", "Your pull request is ready to merge", "noreply@gh-notify.example", "All checks have passed.\n\nThe review is complete and your changes are ready. Thanks for taking the time to get the details right.\n\nOpen the repository to review the final diff."},
		{"Studio North", "Notes from our design session", "hello@studio.example", "A few things worth keeping from today:\n\n• Give the content room to breathe.\n• Make the next action obvious.\n• Let the details do the talking.\n\nI’ve attached the notes. Let’s pick this up next week."},
		{"Arjun Patel", "Dinner on Saturday?", "arjun@example.com", "Found a place I think you’ll like. Small menu, open kitchen, no loud music.\n\nSaturday at 8? Bring whoever you like.\n\nArjun"},
		{"The Creative Independent", "On making things slowly", "letters@example.com", "This week: a conversation about patience, attention, and finding a rhythm that belongs to you.\n\nGood work takes the time it takes.\n\nRead more at https://example.com/interview"},
		{"Linear", "Your weekly project digest", "updates@linear.example", "A little progress, every day.\n\nCompleted this week\n  — Inbox interaction design\n  — Gmail connection flow\n  — Keyboard navigation\n\nNext up: ship something people enjoy using."},
		{"Leah Wilson", "Re: Weekend photos", "leah@example.com", "These turned out so well! The light in the last one is lovely.\n\nThanks for sending them over.\n\nLeah"},
		{"Cloud Railway", "Your September receipt", "billing@example.com", "Your payment has been received.\n\nWorkspace: Personal\nPeriod: September\nAmount: $12.00\n\nThank you."},
		{"Noah", "A playlist for the train", "noah@example.com", "For the next long journey. Mostly instrumental, a little jazz, one or two surprises.\n\nHope you like it."},
	}
	for i, s := range seeds {
		uid := uint32(len(seeds) - i)
		m := Message{UID: uid, Validity: 1, From: s[0], Subject: s[1], Address: s[2], ReplyTo: s[2], To: "you@gmail.com", Date: time.Now().Add(-time.Duration(i*97+12) * time.Minute), Unread: i < 3, Starred: i == 0 || i == 2, MessageID: fmt.Sprintf("demo-%d@example.com", uid)}
		d.letters[uid] = Letter{Message: m, Body: s[3], HTMLKnown: true}
		d.folders[uid] = "INBOX"
	}
	// Every demo message has HTML so the styled reader is always visible.
	demoHTMLContent := map[uint32]string{
		9: `<html><body style="font:16px/1.5 sans-serif;padding:16px"><p>Hey,</p><p>What if we closed the laptops a little earlier this Friday? There's a tiny bookshop near the station that makes <strong>excellent coffee</strong>.</p><p>No agenda. Just a walk, a good book, and some time to catch up.</p><p>Does 4:30 work for you?</p><p>Mira</p></body></html>`,
		8: `<html><body style="font:14px/1.6 sans-serif;padding:16px;color:#24292e"><p>All checks have passed.</p><p>The review is complete and your changes are ready. Thanks for taking the time to get the details right.</p><p><a href="https://github.example/repo/pull/42" style="color:#0366d6">Open the repository</a> to review the final diff.</p><hr style="border:none;border-top:1px solid #e1e4e8"><p style="color:#586069;font-size:12px">GitHub · <a href="https://github.example/settings/notifications" style="color:#586069">Email preferences</a></p></body></html>`,
		6: `<html><body style="font:16px/1.5 sans-serif;padding:16px"><p>Found a place I think you'll like. <em>Small menu, open kitchen, no loud music.</em></p><p>Saturday at 8? Bring whoever you like.</p><p>Arjun</p></body></html>`,
		5: `<html><body style="font:16px/1.5 sans-serif;padding:16px"><h2 style="font-size:20px">On making things slowly</h2><p>This week: a conversation about <em>patience</em>, <em>attention</em>, and finding a rhythm that belongs to you.</p><blockquote style="border-left:3px solid #ccc;margin:12px 0;padding:0 12px;color:#555">Good work takes the time it takes.</blockquote><p><a href="https://example.com/interview">Read more</a></p><p style="color:#888;font-size:13px">The Creative Independent</p></body></html>`,
		4: `<html><body style="font:14px/1.5 sans-serif;padding:16px"><p><strong>A little progress, every day.</strong></p><h3>Completed this week</h3><ul><li>Inbox interaction design</li><li>Gmail connection flow</li><li>Keyboard navigation</li></ul><h3>Next up</h3><p>Ship something people enjoy using.</p><hr style="border:none;border-top:1px solid #e5e5e5"><p style="color:#999;font-size:12px">Linear · Your weekly project digest</p></body></html>`,
		3: `<html><body style="font:16px/1.5 sans-serif;padding:16px"><p>These turned out <strong>so well</strong>! The light in the last one is lovely.</p><p>Thanks for sending them over.</p><p>Leah</p></body></html>`,
		2: `<html><body style="font:14px/1.5 sans-serif;padding:16px"><h2 style="font-size:18px">Your September receipt</h2><table style="border-collapse:collapse;margin:12px 0"><tr><td style="padding:6px 16px 6px 0;color:#666">Workspace</td><td style="padding:6px 0">Personal</td></tr><tr><td style="padding:6px 16px 6px 0;color:#666">Period</td><td style="padding:6px 0">September</td></tr><tr><td style="padding:6px 16px 6px 0;color:#666">Amount</td><td style="padding:6px 0"><strong>$12.00</strong></td></tr></table><p>Thank you.</p><p style="color:#888;font-size:12px">Cloud Railway · <a href="https://example.com/billing" style="color:#888">Billing</a></p></body></html>`,
		1: `<html><body style="font:16px/1.5 sans-serif;padding:16px"><p>For the next long journey. Mostly instrumental, a little jazz, one or two surprises.</p><p>Hope you like it.</p><p>🎵 <a href="https://example.com/playlist">Open the playlist</a></p></body></html>`,
	}
	for uid, html := range demoHTMLContent {
		l := d.letters[uid]
		if l.HTML == "" {
			l.HTML = html
		}
		d.letters[uid] = l
	}
	// UID 9 keeps its richer version with the embedded image; UID 7 keeps demoHTML.
	a := d.letters[7]
	a.Attachments = []Attachment{{Name: "session-notes.txt", Data: []byte("Give the content room to breathe.\nMake the next action obvious.\n")}}
	a.HTML = demoHTML
	d.letters[7] = a
	l := d.letters[9]
	l.ThreadID = "900"
	l.GmailID = "9003"
	l.InReplyTo = "reply@example.com"
	l.References = "<first@example.com> <reply@example.com>"
	l.ReplyHeadersKnown = true
	l.Body = "Hey,\n\nFound our next weekend escape. What do you think?\n\nMira"
	l.Attachments = []Attachment{
		{Name: "weekend-postcard.png", Data: postcard(), ContentID: "postcard", ContentType: "image/png"},
		{Name: "weekend-guide.pdf", Data: weekendGuide},
		{Name: "packing-list.txt", Data: []byte("A weekend by the lake\n\nBring a warm layer, walking shoes, and one good book.\n\nFriday: arrive before sunset.\nSaturday: take the trail beside the lake.\nSunday: coffee, then the train home.\n")},
	}
	l.HTML = `<html><body style="background:#f2efe7;color:#263a30;font:18px/1.6 sans-serif;padding:24px"><h1>A little time outside.</h1><p>Hey,</p><p>Found our next <strong>weekend escape</strong>. What do you think?</p><img src="cid:postcard" alt="A quiet lake at sunset" style="width:100%"><p>No agenda. Just <em>a walk, a good book</em>, and time to catch up.</p><p>Mira</p><blockquote><p>That sounds lovely. Send me a photo when you get a chance!</p></blockquote></body></html>`
	d.letters[9] = l
	first := Letter{Message: Message{UID: 1001, Validity: 1, ThreadID: "900", GmailID: "9001", MessageID: "first@example.com", From: "Mira Chen", Address: "mira@example.com", ReplyTo: "mira@example.com", To: "you@gmail.com", Subject: l.Subject, Date: l.Date.Add(-2 * time.Hour)}, Body: "Found a quiet cabin by the lake.\n\nWould you be up for a weekend away? There are trails nearby and a little cafe in the village.\n\nMira"}
	second := Letter{Message: Message{UID: 1002, Validity: 1, ThreadID: "900", GmailID: "9002", MessageID: "reply@example.com", From: "You", Address: "you@gmail.com", ReplyTo: "you@gmail.com", To: "mira@example.com", Subject: "Re: " + l.Subject, Date: l.Date.Add(-time.Hour)}, Body: "That sounds lovely. Send me a photo when you get a chance!\n\nOn Monday, Mira Chen wrote:\n> Found a quiet cabin by the lake.\n> Would you be up for a weekend away?"}
	latest := l
	first.ReplyHeadersKnown = true
	first.HTMLKnown = true
	second.HTMLKnown = true
	second.InReplyTo = "first@example.com"
	second.References = "<first@example.com>"
	second.ReplyHeadersKnown = true
	latest.UID = 1003
	d.threads["900"] = []Letter{first, second, latest}
	// Sample Drafts mailbox: a reply, a list for Vim line selections, and an
	// unaddressed note, so editing, discarding and deleting drafts can be tried.
	for _, draft := range []Draft{
		{To: "arjun@example.com", Subject: "Re: Dinner on Saturday?", InReplyTo: "demo-6@example.com", Body: "Saturday at 8 sounds perfect.\n\nI'll bring dessert. Any requests?\n\n"},
		{To: "mira@example.com", Subject: "Friday plan", Body: "Plan for Friday:\n\n- Leave the office at 4:15\n- Bookshop by the station\n- Coffee, then a walk by the river\n- Dinner somewhere quiet\n\nAnything you would add?"},
		{Subject: "Ideas for the newsletter", Body: "Half-finished thoughts:\n\nWrite less, but better.\nOne photo per issue.\nEnd with a question readers can answer."},
	} {
		d.putDraft("", draft)
	}
	return d
}

// Drafts lists the sample Drafts mailbox. Demo drafts live only in memory.
func (d *Demo) Drafts() []RemoteDraft {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []RemoteDraft
	for uid := uint32(1); uid <= uint32(len(d.letters)); uid++ {
		if l := d.letters[uid]; d.folders[uid] == "Drafts" {
			out = append(out, RemoteDraft{Ref: DraftRef{Provider: "demo", ID: l.GmailID, Folder: "Drafts"}, Draft: Draft{To: l.To, Subject: l.Subject, Body: l.Body, InReplyTo: l.InReplyTo, Attachments: l.Attachments}, Updated: l.Date})
		}
	}
	return out
}

// PutDraft stands in for provider draft synchronization: it creates or
// replaces a sample draft and returns its identity.
func (d *Demo) PutDraft(id string, draft Draft) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.putDraft(id, draft)
}

func (d *Demo) putDraft(id string, draft Draft) string {
	uid := uint32(0)
	for candidate, l := range d.letters {
		if id != "" && l.GmailID == id && d.folders[candidate] == "Drafts" {
			uid = candidate
		}
	}
	if uid == 0 {
		// UIDs stay contiguous: List walks 1..len(letters).
		uid = uint32(len(d.letters) + 1)
		id = fmt.Sprintf("draft-%d", uid)
	}
	d.letters[uid] = Letter{Message: Message{UID: uid, Validity: 1, GmailID: id, IsDraft: true, Unread: false, From: "You", Address: "you@gmail.com", To: draft.To, Subject: draft.Subject, InReplyTo: draft.InReplyTo, Date: time.Now()}, Body: draft.Body, Attachments: draft.Attachments, HTMLKnown: true}
	d.folders[uid] = "Drafts"
	return id
}

// DropDraft removes a sample draft, as a provider draft deletion would.
func (d *Demo) DropDraft(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for uid, l := range d.letters {
		if id != "" && l.GmailID == id && d.folders[uid] == "Drafts" {
			d.folders[uid] = "" // hidden everywhere; the UID stays allocated
		}
	}
}
func (d *Demo) Folders() ([]Folder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Folder{{"Inbox", "INBOX", FolderInbox}, {"Starred", "Starred", FolderStarred}, {"Sent", "Sent", FolderSent}, {"Drafts", "Drafts", FolderDrafts}, {"All mail", "All", FolderAll}, {"Trash", "Trash", FolderTrash}}, d.extraFolders...), nil
}

func (d *Demo) List(folder, query string, limit int) (Page, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := Page{}
	for uid := uint32(len(d.letters)); uid > 0; uid-- {
		l, ok := d.letters[uid]
		if !ok {
			continue
		}
		f := d.folders[uid]
		match := f != "" && (f == folder || slices.Contains(d.labels[uid], folder) || (folder == "All" && f != "Trash") || (folder == "Starred" && l.Starred && f != "Trash"))
		if !match {
			continue
		}
		if strings.Contains(query, "is:unread") && !l.Unread {
			continue
		}
		textQuery := strings.TrimSpace(strings.ReplaceAll(query, "is:unread", ""))
		if !strings.Contains(strings.ToLower(l.Subject+" "+l.From+" "+l.Body), strings.ToLower(textQuery)) {
			continue
		}
		p.Total++
		if len(p.Messages) < limit {
			p.Messages = append(p.Messages, l.Message)
		}
	}
	return p, nil
}
func (d *Demo) Read(_ context.Context, folder string, msg Message) (Letter, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if msg.ThreadID != "" && msg.GmailID != "" {
		for _, l := range d.threads[msg.ThreadID] {
			if l.GmailID == msg.GmailID {
				l.Message = msg
				return l, nil
			}
		}
	}
	l, ok := d.letters[msg.UID]
	if !ok {
		return Letter{}, fmt.Errorf("message not found")
	}
	return l, nil
}
func (d *Demo) Flag(folder string, msg Message, flag Flag, value bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.letters[msg.UID]
	SetMessageFlag(&l.Message, flag, value)
	d.letters[msg.UID] = l
	return nil
}
func (d *Demo) Move(folder string, msg Message, destination string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.folders[msg.UID] = destination
	return nil
}
func (d *Demo) Send(draft Draft) error {
	if _, _, err := Encode("you@gmail.com", draft); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	uid := uint32(len(d.letters) + 1)
	d.letters[uid] = Letter{Message: Message{UID: uid, Validity: 1, From: "You", Address: "you@gmail.com", To: draft.To, Subject: draft.Subject, Date: time.Now()}, Body: draft.Body}
	d.folders[uid] = "Sent"
	return nil
}

func (d *Demo) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	if before != 0 && validity != 1 {
		return Page{}, ErrMailboxChanged
	}
	all, err := d.List(folder, query, int(^uint(0)>>1))
	if err != nil {
		return Page{}, err
	}
	result := Page{Total: all.Total, Validity: 1}
	for _, m := range all.Messages {
		if before == 0 || m.UID < before {
			result.Messages = append(result.Messages, m)
		}
	}
	if len(result.Messages) > limit {
		result.Messages = result.Messages[:limit]
		result.NextBefore = result.Messages[len(result.Messages)-1].UID
	}
	return result, nil
}
