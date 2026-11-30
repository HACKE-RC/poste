package ui

// appMode is the screen that owns the keyboard when no popup is open.
type appMode string

const (
	modeOnboarding appMode = "onboarding"
	modeSetup      appMode = "setup"
	modeConnecting appMode = "connecting"
	modeMail       appMode = "mail"
	modeCompose    appMode = "compose"
)

// confirmKind is the question the footer or the composer is waiting on.
type confirmKind string

const (
	confirmNone         confirmKind = ""
	confirmTrash        confirmKind = "trash"
	confirmSend         confirmKind = "send"
	confirmSendConflict confirmKind = "send-conflict"
	confirmDraft        confirmKind = "draft"
	confirmQuit         confirmKind = "quit"
)

// pane is the mail-screen column that has keyboard focus.
type pane int

const (
	paneFolders pane = iota
	paneList
	paneReader
)
