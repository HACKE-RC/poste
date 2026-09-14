package main

import (
	"flag"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"poste/internal/ui"
)

func main() {
	demo := flag.Bool("demo", false, "explore a sample inbox without connecting to Gmail")
	logout := flag.Bool("logout", false, "remove the remembered account and its app password")
	clearCache := flag.Bool("clear-cache", false, "remove cached mail for the remembered account")
	version := flag.Bool("version", false, "print version")
	flag.Parse()
	if *version {
		fmt.Println("poste 0.5.1")
		return
	}
	if *clearCache {
		c, err := account.Load()
		if err != nil {
			fmt.Fprintln(os.Stderr, "No remembered account")
			os.Exit(1)
		}
		store, err := mailbox.OpenStore(c.Email)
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
	defer func() { fmt.Print(ui.ClearImages()) }()
	if _, err := tea.NewProgram(ui.New(*demo), tea.WithAltScreen(), tea.WithMouseCellMotion()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
