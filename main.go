package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/background"
	"github.com/hacke-rc/poste/internal/buildinfo"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
	"github.com/hacke-rc/poste/internal/terminaltext"
	"github.com/hacke-rc/poste/internal/ui"
	"github.com/hacke-rc/poste/internal/update"
)

type options struct {
	demo               bool
	onboarding         bool
	logout             bool
	clearCache         bool
	version            bool
	versionJSON        bool
	update             bool
	source             string
	googleClient       string
	addGoogle          bool
	addFastmail        bool
	microsoftClientID  string
	microsoftTenant    string
	addMicrosoft       bool
	theme              string
	listThemes         bool
	backgroundSync     bool
	installBackground  bool
	removeBackground   bool
	backgroundStatus   bool
	notificationListen string
	openMessage        string
	resume             string
}

func parseOptions() options {
	var o options
	flag.BoolVar(&o.demo, "demo", false, "explore a sample inbox without connecting an account")
	flag.BoolVar(&o.onboarding, "onboarding", false, "open the interactive welcome & onboarding setup")
	flag.BoolVar(&o.logout, "logout", false, "remove the last active account and its saved credentials")
	flag.BoolVar(&o.clearCache, "clear-cache", false, "remove cached mail for the last active account")
	flag.BoolVar(&o.version, "version", false, "print version")
	flag.BoolVar(&o.versionJSON, "version-json", false, "print machine-readable release and Git build identity")
	flag.BoolVar(&o.update, "update", false, "build and install the local checkout; restart an active daemon")
	flag.StringVar(&o.source, "source", "", "local Poste checkout to use with --update")
	flag.StringVar(&o.googleClient, "google-client", "", "import a Google Desktop app OAuth client JSON file")
	flag.BoolVar(&o.addGoogle, "add-google", false, "sign in to a Gmail mailbox in your browser")
	flag.BoolVar(&o.addFastmail, "add-fastmail", false, "sign in to a Fastmail mailbox in your browser")
	flag.StringVar(&o.microsoftClientID, "microsoft-client-id", "", "save the public Microsoft Application (client) ID")
	flag.StringVar(&o.microsoftTenant, "microsoft-tenant", "", "save the Microsoft Directory (tenant) ID, or common")
	flag.BoolVar(&o.addMicrosoft, "add-microsoft", false, "sign in to a Microsoft mailbox in your browser")
	flag.StringVar(&o.theme, "theme", "", "theme for this launch (T opens the saved theme picker)")
	flag.BoolVar(&o.listThemes, "list-themes", false, "list built-in themes")
	flag.BoolVar(&o.backgroundSync, "background-sync", false, "run the background mail cache worker")
	flag.BoolVar(&o.installBackground, "install-background", false, "install and start background mail sync")
	flag.BoolVar(&o.removeBackground, "remove-background", false, "stop and remove background mail sync")
	flag.BoolVar(&o.backgroundStatus, "background-status", false, "show background mail sync status")
	flag.StringVar(&o.notificationListen, "notification-listen", "", "internal desktop notification listener")
	flag.StringVar(&o.openMessage, "open-message", "", "open a private notification target")
	flag.StringVar(&o.resume, "resume", "", "reopen the account and message a terminal restart left (sent by the terminal)")
	flag.Parse()
	return o
}

func main() {
	if err := run(parseOptions()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run executes the first requested command in precedence order; with none, it
// starts the TUI.
func run(o options) error {
	switch {
	case o.versionJSON:
		return json.NewEncoder(os.Stdout).Encode(buildinfo.Current())
	case o.version:
		fmt.Println(buildinfo.Current().String())
		return nil
	case o.update:
		ctx, stop := interruptible()
		defer stop()
		return update.Run(ctx, update.Options{Source: o.source, Output: os.Stdout})
	case o.source != "":
		return errors.New("--source requires --update")
	case o.notificationListen != "":
		// Must stay ahead of everything that touches accounts or the terminal.
		ctx, stop := interruptible()
		defer stop()
		return notify.Listen(ctx, o.notificationListen)
	}

	if o.openMessage != "" {
		running, err := notify.RequestOpen(context.Background(), o.openMessage)
		if err != nil || running {
			return err
		}
		// No running instance took the request: this process becomes the TUI,
		// unless another command below was also given.
	}
	if o.microsoftTenant != "" {
		if err := account.ConfigureMicrosoftTenant(o.microsoftTenant); err != nil {
			return err
		}
		if o.microsoftClientID == "" && !o.addMicrosoft {
			fmt.Println("Microsoft tenant configured.")
			return nil
		}
	}

	switch {
	case o.googleClient != "":
		return configureGoogle(o.googleClient)
	case o.addGoogle:
		return addGoogle()
	case o.addFastmail:
		return addFastmail()
	case o.microsoftClientID != "":
		return configureMicrosoft(o.microsoftClientID)
	case o.addMicrosoft:
		return addMicrosoft()
	case o.listThemes:
		for _, t := range ui.Themes() {
			fmt.Printf("%-24s %s\n", t.ID, t.Name)
		}
		return nil
	case o.backgroundSync:
		ctx, stop := interruptible()
		defer stop()
		fmt.Println("Starting background mail sync:", buildinfo.Current().String())
		return background.Run(ctx, os.Stdout)
	case o.installBackground:
		return announce(background.InstallCurrent(), "Background mail sync installed and started.")
	case o.removeBackground:
		return announce(background.Remove(), "Background mail sync removed.")
	case o.backgroundStatus:
		return printBackgroundStatus()
	case o.clearCache:
		return clearCache()
	case o.logout:
		return announce(account.Forget(), "Remembered account removed.")
	}
	return runTUI(o.demo, o.onboarding, o.theme, o.resume)
}

func interruptible() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// announce prints the confirmation of a command that succeeded.
func announce(err error, confirmation string) error {
	if err != nil {
		return err
	}
	fmt.Println(confirmation)
	return nil
}

func configureGoogle(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read Google client configuration: %w", err)
	}
	return announce(account.ConfigureGoogle(data), "Google sign-in configured. Run poste --add-google to sign in through your browser.")
}

func openBrowserURL(ctx context.Context, url string) {
	cmd := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmd = "open"
	}
	openCtx, closeOpen := context.WithTimeout(ctx, 10*time.Second)
	defer closeOpen()
	_ = exec.CommandContext(openCtx, cmd, url).Run()
}

func addOAuth(provider string, connect func(ctx context.Context) (string, error)) error {
	parent, stop := interruptible()
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	notice, err := connect(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("%s account connected.\n", provider)
	if notice != "" {
		fmt.Println(notice)
	}
	return nil
}

func addGoogle() error {
	return addOAuth("Google", func(ctx context.Context) (string, error) {
		login, err := account.BeginGoogle(ctx)
		if err != nil {
			return "", err
		}
		defer login.Close()
		fmt.Printf("Open %s\nWaiting for Google sign-in…\n", login.URL)
		openBrowserURL(ctx, login.URL)
		result, err := account.ConnectGoogle(ctx, login, true, "")
		if err != nil {
			return "", err
		}
		defer result.Service.Close()
		return result.Notice, nil
	})
}

func addFastmail() error {
	return addOAuth("Fastmail", func(ctx context.Context) (string, error) {
		login, err := account.BeginFastmail(ctx)
		if err != nil {
			return "", err
		}
		defer login.Close()
		fmt.Printf("Open %s\nWaiting for Fastmail sign-in…\n", login.URL)
		openBrowserURL(ctx, login.URL)
		result, err := account.ConnectFastmail(ctx, login, true, "")
		if err != nil {
			return "", err
		}
		defer result.Service.Close()
		return result.Notice, nil
	})
}

func configureMicrosoft(clientID string) error {
	err := account.ConfigureMicrosoft(clientID)
	return announce(err, "Microsoft sign-in configured. In Poste, choose Ctrl+A → Add account → Microsoft Outlook.")
}

func addMicrosoft() error {
	return addOAuth("Microsoft", func(ctx context.Context) (string, error) {
		login, err := account.BeginMicrosoft(ctx)
		if err != nil {
			return "", err
		}
		fmt.Printf("Open https://microsoft.com/devicelogin and enter: %s\nWaiting for sign-in…\n", login.Code.UserCode)
		result, err := account.ConnectMicrosoft(ctx, login, true, "")
		if err != nil {
			return "", err
		}
		defer result.Service.Close()
		return result.Notice, nil
	})
}

func printBackgroundStatus() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// A failed inspection can still describe the service up to the failure.
	status, err := background.DetailedStatus(ctx)
	if status != "" {
		fmt.Println("Background mail sync:", status)
	}
	return err
}

func clearCache() error {
	c, err := account.Load()
	if err != nil {
		return errors.New("No remembered account")
	}
	store, err := mailbox.OpenStore(c.AccountKey)
	if err != nil {
		return err
	}
	return announce(store.Clear(), "Cached mail removed.")
}

func runTUI(demo, onboarding bool, theme, resume string) error {
	// Unreadable preferences or an unknown saved theme leave the built-in theme.
	if prefs, err := account.LoadPreferences(); err == nil {
		_ = ui.SetTheme(prefs.Theme)
	}
	if theme != "" {
		if err := ui.SetTheme(theme); err != nil {
			return err
		}
	}
	var app ui.App
	if resume != "" && !demo {
		resumed, err := ui.NewResumedApp(resume)
		if err != nil {
			return err
		}
		app = resumed
	} else {
		app = ui.NewApp(demo)
	}
	if onboarding {
		app.OpenOnboarding()
	}
	defer func() { fmt.Print(ui.ClearImages()) }()
	defer notify.ClearPresence()
	terminaltext.Enable(ui.KittyTextSizingAvailable())
	output := terminaltext.NewWriter(os.Stdout)
	defer output.Flush()
	options := []tea.ProgramOption{tea.WithOutput(output), tea.WithFilter(ui.FilterMotion)}
	if ui.KittyGraphics() {
		// Kitty finds a picture by the 24-bit colour of its placeholder cells,
		// so that colour must reach the terminal unreduced.
		options = append(options, tea.WithColorProfile(colorprofile.TrueColor))
	}
	program := tea.NewProgram(app, options...)
	final, err := program.Run()
	if app, ok := final.(ui.App); ok {
		app.CloseDictation()
	}
	ui.CloseOriginalHTML()
	return err
}
