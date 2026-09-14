package mailbox

import "time"

type Folder struct{ Name, Path, Role string }
type Message struct {
	InReplyTo                                      string
	References                                     string
	ReplyHeadersKnown                              bool
	GmailID, ThreadID                              string
	UID, Validity                                  uint32
	Subject, From, Address, To, ReplyTo, MessageID string
	Date                                           time.Time
	Unread, Starred                                bool
	Size                                           uint32
}
type Attachment struct {
	Name                   string
	Data                   []byte
	ContentID, ContentType string
}
type Letter struct {
	Message
	Body        string
	HTML        string
	HTMLKnown   bool
	Attachments []Attachment
}
type Draft struct{ To, Subject, Body, InReplyTo string }
type Page struct {
	Messages             []Message
	Total                int
	NextBefore, Validity uint32
}
type Service interface {
	Folders() ([]Folder, error)
	List(folder, query string, limit int) (Page, error)
	ListPage(folder, query string, before, validity uint32, limit int) (Page, error)
	Read(folder string, msg Message) (Letter, error)
	Flag(folder string, msg Message, flag string, value bool) error
	Move(folder string, msg Message, destination string) error
	Send(Draft) error
}
