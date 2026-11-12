package mailbox

import (
	"context"
	"time"
)

type FolderRole string

const (
	FolderInbox     FolderRole = "inbox"
	FolderStarred   FolderRole = "starred"
	FolderSent      FolderRole = "sent"
	FolderDrafts    FolderRole = "drafts"
	FolderAll       FolderRole = "all"
	FolderImportant FolderRole = "important"
	FolderLabel     FolderRole = "label"
	FolderSpam      FolderRole = "spam"
	FolderTrash     FolderRole = "trash"
	FolderRegular   FolderRole = "folder"
	FolderArchive   FolderRole = "archive"
	FolderAggregate FolderRole = "aggregate"
)

type Flag string

const (
	FlagSeen    Flag = `\Seen`
	FlagStarred Flag = `\Flagged`
)

type Folder struct {
	Name, Path string
	Role       FolderRole
}
type Message struct {
	Source                                             *Source `json:",omitempty"`
	InReplyTo                                          string
	References                                         string
	ReplyHeadersKnown                                  bool
	GmailID, ThreadID                                  string
	RemoteID                                           string
	UID, Validity                                      uint32
	Subject, From, Address, To, CC, ReplyTo, MessageID string
	Date                                               time.Time
	Unread, Starred                                    bool
	IsDraft                                            bool
	Size                                               uint32
}
type Attachment struct {
	Name                   string
	Data                   []byte
	ContentID, ContentType string
}
type RemoteImage struct {
	URL, ContentType string
	Data             []byte
	Saved            time.Time
}
type Letter struct {
	Message
	Body        string
	HTML        string
	HTMLKnown   bool
	Attachments []Attachment
}
type Draft struct {
	To, CC, BCC, Subject, Body, InReplyTo, ReplyTo string
	Attachments                                    []Attachment
}
type Page struct {
	Notice               string `json:",omitempty"`
	Messages             []Message
	Total                int
	NextBefore, Validity uint32
}
type Service interface {
	Folders() ([]Folder, error)
	// List is the first page of a listing its caller always waits for.
	List(folder, query string, limit int) (Page, error)
	// ListPage stops its provider work and returns ctx.Err() once ctx ends, so
	// a caller can abandon a listing whose answer it no longer wants.
	ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error)
	Read(ctx context.Context, folder string, msg Message) (Letter, error)
	Flag(folder string, msg Message, flag Flag, value bool) error
	Move(folder string, msg Message, destination string) error
	Send(Draft) error
}

// As returns the outermost layer of s that provides the optional capability T.
// A decorator exposes the service it wraps through Unwrap and declares a
// capability method only when it intercepts the call; everything else is found
// on the layer beneath it, so wrappers never forward capabilities by hand.
func As[T any](s Service) (T, bool) {
	for {
		if capability, ok := s.(T); ok {
			return capability, true
		}
		wrapper, ok := s.(interface{ Unwrap() Service })
		if !ok {
			var none T
			return none, false
		}
		s = wrapper.Unwrap()
	}
}

// BackgroundPager lets speculative list work use resources that cannot delay
// interactive reads. It honors ctx like Service.ListPage.
type BackgroundPager interface {
	ListPageBackground(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error)
}

func ListPageBackground(ctx context.Context, service Service, folder, query string, before, validity uint32, limit int) (Page, error) {
	if pager, ok := As[BackgroundPager](service); ok {
		return pager.ListPageBackground(ctx, folder, query, before, validity, limit)
	}
	return service.ListPage(ctx, folder, query, before, validity, limit)
}

// SearchPreviewer returns incomplete, cached-only matches with native message
// identities. It must not contact providers or sign in, and unsupported local
// syntax is an error rather than an interpretation of provider-only grammar.
// Preview pages have no continuation cursor and their Total is only local.
type SearchPreviewer interface {
	SearchPreview(ctx context.Context, folder, query string, limit int) (Page, error)
}

// Resumer is a provider that can go online from the folders remembered from
// an earlier session, without listing them first.
type Resumer interface {
	// Resume signs in. Until Folders is next called, folders say where the
	// account's mailboxes are.
	Resume(folders []Folder) error
	// Folders lists them. Found with As, this is the provider's own answer,
	// not that of a cache above it.
	Folders() ([]Folder, error)
}

// FolderSeeder remembers known mailbox roles without contacting the provider.
// A fresh page supplied by the local daemon can establish startup connectivity;
// the direct provider signs in lazily when another operation needs it.
type FolderSeeder interface {
	SeedFolders(folders []Folder)
}
