package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/background"
	"poste/internal/buildinfo"
	"poste/internal/mailbox"
	"poste/internal/notify"
	"poste/internal/otp"
	"poste/internal/terminaltext"
	"poste/internal/ui"
	"poste/internal/update"
)

func main() {
	demo := flag.Bool("demo", false, "explore a sample inbox without connecting an account")
	logout := flag.Bool("logout", false, "remove the last active account and its saved credentials")
	clearCache := flag.Bool("clear-cache", false, "remove cached mail for the last active account")
	version := flag.Bool("version", false, "print version")
	versionJSON := flag.Bool("version-json", false, "print machine-readable release and Git build identity")
	updateBuild := flag.Bool("update", false, "build and install the local checkout; restart an active daemon")
	source := flag.String("source", "", "local Poste checkout to use with --update")
	microsoftClientID := flag.String("microsoft-client-id", "", "save the public Microsoft Application (client) ID")
	microsoftTenant := flag.String("microsoft-tenant", "", "save the Microsoft Directory (tenant) ID, or common")
	addMicrosoft := flag.Bool("add-microsoft", false, "sign in to a Microsoft mailbox in your browser")
	theme := flag.String("theme", "", "theme for this launch (T opens the saved theme picker)")
	listThemes := flag.Bool("list-themes", false, "list built-in themes")
	backgroundSync := flag.Bool("background-sync", false, "run the background mail cache worker")
	installBackground := flag.Bool("install-background", false, "install and start background mail sync")
	removeBackground := flag.Bool("remove-background", false, "stop and remove background mail sync")
	backgroundStatus := flag.Bool("background-status", false, "show background mail sync status")
	prepareOTP := flag.Bool("prepare-otp", false, "prepare the local GLiNER2.5 Small OTP model")
	notificationListen := flag.String("notification-listen", "", "internal desktop notification listener")
	openMessage := flag.String("open-message", "", "open a private notification target")
	flag.Parse()
	if *versionJSON {
		if err := json.NewEncoder(os.Stdout).Encode(buildinfo.Current()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *version {
		fmt.Println(buildinfo.Current().String())
		return
	}
	if *updateBuild {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := update.Run(ctx, update.Options{Source: *source, Output: os.Stdout}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *source != "" {
		fmt.Fprintln(os.Stderr, "--source requires --update")
		os.Exit(1)
	}
	if *notificationListen != "" {
		if err := notify.Listen(context.Background(), *notificationListen); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *openMessage != "" {
		running, err := notify.RequestOpen(context.Background(), *openMessage)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if running {
			return
		}
	}
	if *prepareOTP {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		_, err := otp.Default.Extract(ctx, "")
		otp.Default.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("GLiNER2.5 Small is ready for local OTP extraction.")
		return
	}
	if *microsoftTenant != "" {
		if err := account.ConfigureMicrosoftTenant(*microsoftTenant); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if *microsoftClientID == "" && !*addMicrosoft {
			fmt.Println("Microsoft tenant configured.")
			return
		}
	}
	if *microsoftClientID != "" {
		if err := account.ConfigureMicrosoft(*microsoftClientID); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Microsoft sign-in configured. In Poste, choose Ctrl+A → Add account → Microsoft Outlook.")
		return
	}
	if *addMicrosoft {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		login, err := account.BeginMicrosoft(ctx)
		if err == nil {
			fmt.Printf("Open https://microsoft.com/devicelogin and enter: %s\nWaiting for sign-in…\n", login.Code.UserCode)
			var result account.MicrosoftConnection
			result, err = account.ConnectMicrosoft(ctx, login, true, "")
			if err == nil {
				fmt.Println("Microsoft account connected.")
				if result.Notice != "" {
					fmt.Println(result.Notice)
				}
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *listThemes {
		for _, t := range ui.Themes() {
			fmt.Printf("%-24s %s\n", t.ID, t.Name)
		}
		return
	}
	if *backgroundSync {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		fmt.Println("Starting background mail sync:", buildinfo.Current().String())
		if err := background.Run(ctx, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *installBackground {
		if err := background.InstallCurrent(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Background mail sync installed and started.")
		return
	}
	if *removeBackground {
		if err := background.Remove(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Background mail sync removed.")
		return
	}
	if *backgroundStatus {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		status, err := background.DetailedStatus(ctx)
		if status != "" {
			fmt.Println("Background mail sync:", status)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *clearCache {
		c, err := account.Load()
		if err != nil {
			fmt.Fprintln(os.Stderr, "No remembered account")
			os.Exit(1)
		}
		store, err := mailbox.OpenStore(c.AccountKey)
		if err == nil {
			err = store.Clear()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Cached mail removed.")
		return
	}
	if *logout {
		if err := account.Forget(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Remembered account removed.")
		return
	}
	prefs, err := account.LoadPreferences()
	if err == nil {
		_ = ui.SetTheme(prefs.Theme)
	}
	if *theme != "" {
		if err := ui.SetTheme(*theme); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	defer func() { fmt.Print(ui.ClearImages()) }()
	defer otp.Default.Close()
	defer notify.ClearPresence()
	if !*demo && otp.Installed() {
		go func() { _, _ = otp.Default.Extract(context.Background(), "") }()
	}
	terminaltext.Enable(ui.KittyTextSizingAvailable())
	output := terminaltext.NewWriter(os.Stdout)
	ui.SetClipboardOutput(output)
	defer output.Flush()
	if _, err := tea.NewProgram(ui.NewApp(*demo), tea.WithOutput(output), tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus()).Run(); err != nil {
		otp.Default.Close()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
