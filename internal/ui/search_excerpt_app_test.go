package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Run the actual account-scoped App through Bubble Tea: a Model-only test
// cannot catch command messages swallowed by the account wrapper.
type excerptRuntime struct {
	App
	start tea.Cmd
}

func (m excerptRuntime) Init() tea.Cmd { return m.start }
func (m excerptRuntime) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.App.Update(msg)
	m.App = next.(App)
	for _, message := range m.messages {
		if !m.searchExcerpts.rows[m.searchExcerptKey(message)].done {
			return m, cmd
		}
	}
	return m, tea.Quit
}

type excerptMailbox struct {
	mailbox.Service
	reads   []uint32
	failUID uint32
}

func (s *excerptMailbox) Read(_ context.Context, _ string, message mailbox.Message) (mailbox.Letter, error) {
	s.reads = append(s.reads, message.UID)
	if message.UID == s.failUID {
		return mailbox.Letter{}, mailbox.ErrOffline
	}
	return mailbox.Letter{
		Message: message,
		HTML:    fmt.Sprintf(`<p>Conference news</p><img alt="Speaker %d headshot">`, message.UID),
	}, nil
}

func (s *excerptMailbox) ReadEach(ctx context.Context, folder string, messages []mailbox.Message, each func(int, mailbox.ReadResult)) {
	for i, message := range messages {
		letter, err := s.Read(ctx, folder, message)
		each(i, mailbox.ReadResult{Letter: letter, Err: err})
	}
}

func TestSearchExcerptsFinishThroughAppRuntime(t *testing.T) {
	for _, tc := range []struct {
		name    string
		count   int
		failUID uint32
	}{
		{"single", 1, 0},
		{"multiple", 3, 0},
		{"failed middle read", 3, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixture(t)
			m.query = `"headshot"`
			m.messages = m.messages[:tc.count]
			for i := range m.messages {
				m.messages[i].UID = uint32(i + 1)
			}
			service := &excerptMailbox{Service: m.service, failUID: tc.failUID}
			m.service = service
			cmd := m.requestSearchExcerpts()
			runtime := excerptRuntime{App: App{m}, start: scopeCommand(m.generation, cmd)}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			program := tea.NewProgram(runtime, tea.WithContext(ctx), tea.WithInput(nil), tea.WithWindowSize(m.width, m.height), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithoutSignalHandler())
			result, err := program.Run()
			if err != nil {
				t.Fatalf("excerpt reads did not finish through App: %v", err)
			}
			finished := result.(excerptRuntime)
			list := ansi.Strip(finished.messageList(finished.listWidth(), finished.contentHeight()))
			for _, message := range m.messages {
				excerpt := finished.searchExcerpts.rows[finished.searchExcerptKey(message)]
				if message.UID == tc.failUID {
					if !excerpt.done || excerpt.downloadOK {
						t.Errorf("failed read did not settle: %+v", excerpt)
					}
					continue
				}
				if !excerpt.done || !excerpt.downloadOK || excerpt.where != "image" || excerpt.hit != "headshot" {
					t.Errorf("message %d did not explain its hidden image match: %+v", message.UID, excerpt)
				}
			}
			if strings.Contains(list, "finding the match") {
				t.Fatal("completed results still show a loading indicator")
			}
		})
	}
}

func TestClearedSearchStopsFurtherExcerptReads(t *testing.T) {
	m := fixture(t)
	m.query = "headshot"
	m.messages = m.messages[:3]
	service := &excerptMailbox{Service: m.service}
	m.service = service
	read := scopeCommand(m.generation, m.requestSearchExcerpts())
	m.query = ""
	app := App{m}
	next, cmd := app.Update(read())
	app = next.(App)
	if cmd != nil || len(service.reads) != 1 || app.searchExcerpts.pending != nil {
		t.Fatal("clearing search did not stop the queue after its in-flight read")
	}
	if strings.Contains(ansi.Strip(app.messageList(app.listWidth(), app.contentHeight())), "image:") {
		t.Fatal("cleared search still shows excerpts")
	}
}

func TestInactiveAccountExcerptFinishesWithoutStartingMoreReads(t *testing.T) {
	saved := fixture(t)
	saved.query = "headshot"
	saved.messages = saved.messages[:3]
	service := &excerptMailbox{Service: saved.service}
	saved.service = service
	read := scopeCommand(saved.generation, saved.requestSearchExcerpts())
	active := fixture(t)
	active.email = "another@example.test"
	active.accountViews = map[string]*Model{strings.ToLower(saved.email): &saved}
	app := App{active}
	next, cmd := app.Update(read())
	app = next.(App)
	if cmd != nil || len(service.reads) != 1 || saved.searchExcerpts.pending != nil {
		t.Fatal("inactive account did not finish its read and pause remaining work")
	}
	if !saved.searchExcerpts.rows[saved.searchExcerptKey(saved.messages[0])].done || app.searchExcerpts.rows != nil {
		t.Fatal("inactive excerpt was lost or applied to the other account")
	}
	// Returning to the saved view resumes with the next missing row.
	app = App{saved}
	read = app.Model.requestSearchExcerpts()
	next, _ = app.Update(scopeCommand(saved.generation, read)())
	app = next.(App)
	if len(service.reads) != 3 || !app.searchExcerpts.rows[app.searchExcerptKey(app.messages[1])].done || !app.searchExcerpts.rows[app.searchExcerptKey(app.messages[2])].done {
		t.Fatal("returning to the saved account did not resume visible excerpt reads together")
	}
}

func TestNewSearchDiscardsOldExcerptCompletion(t *testing.T) {
	m := fixture(t)
	m.query = "headshot"
	m.messages = m.messages[:3]
	service := &excerptMailbox{Service: m.service}
	m.service = service
	oldRead := scopeCommand(m.generation, m.requestSearchExcerpts())
	m.query = "conference"
	newRead := scopeCommand(m.generation, m.requestSearchExcerpts())
	app := App{m}
	next, cmd := app.Update(oldRead())
	app = next.(App)
	if cmd != nil || app.searchExcerpts.rows[app.searchExcerptKey(app.messages[0])].done {
		t.Fatal("old query completion changed the new search queue")
	}
	next, _ = app.Update(newRead())
	app = next.(App)
	if excerpt := app.searchExcerpts.rows[app.searchExcerptKey(app.messages[0])]; !excerpt.done || excerpt.hit != "Conference" {
		t.Fatalf("new query did not receive its own excerpt: %+v", excerpt)
	}
}
