//go:build js && wasm

// Command poste-web runs `poste --demo` in a browser. The page draws the
// terminal with xterm.js and talks to this program through three globals:
//
//	posteInput(text)          keys and mouse reports typed into the terminal
//	posteResize(cols, rows)   the terminal's new size
//	posteOutput(text)         set by the page; receives everything poste draws
//
// The page calls posteStart(cols, rows, theme) once posteOutput is set, and
// posteStop() to end it early. theme is a poste theme ID and may be left out
// for the default. When the demo ends either way, posteExit() is called so
// the page can offer to start again.
// scripts/wasm.sh builds it; no account, network, or disk is touched.
package main

import (
	"io"
	"syscall/js"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/hacke-rc/poste/internal/terminaltext"
	"github.com/hacke-rc/poste/internal/ui"
)

// output hands each frame to the page as one string.
type output struct{}

func (output) Write(b []byte) (int, error) {
	js.Global().Call("posteOutput", string(b))
	return len(b), nil
}

func main() {
	// The page draws each Devanagari group as one shaped string in the cells
	// poste reserves for it (site/try/try.js), but it has no scaled text, so
	// headings stay normal size. Output skips terminaltext.NewWriter: xterm.js
	// has no OSC 66, and it ignores the markers that come with each group.
	terminaltext.EnableUnscaled()
	var input *io.PipeWriter
	var program *tea.Program
	js.Global().Set("posteInput", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if input != nil && len(args) == 1 {
			text := args[0].String()
			// A pipe write waits for the reader, which the page's event
			// loop must not do.
			go func() { _, _ = io.WriteString(input, text) }()
		}
		return nil
	}))
	js.Global().Set("posteResize", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if program != nil && len(args) == 2 {
			program.Send(tea.WindowSizeMsg{Width: args[0].Int(), Height: args[1].Int()})
		}
		return nil
	}))
	js.Global().Set("posteStop", js.FuncOf(func(js.Value, []js.Value) any {
		if program != nil {
			program.Kill()
		}
		return nil
	}))
	js.Global().Set("posteStart", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if program != nil || len(args) < 2 {
			return nil
		}
		if len(args) > 2 {
			// An unknown ID leaves the theme as it was.
			_ = ui.SetTheme(args[2].String())
		}
		var reader *io.PipeReader
		reader, input = io.Pipe()
		program = tea.NewProgram(ui.NewApp(true),
			tea.WithInput(reader),
			tea.WithOutput(output{}),
			tea.WithWindowSize(args[0].Int(), args[1].Int()),
			tea.WithEnvironment([]string{"TERM=xterm-256color", "COLORTERM=truecolor"}),
			tea.WithColorProfile(colorprofile.TrueColor),
			tea.WithFilter(ui.FilterMotion),
		)
		go func() {
			_, _ = program.Run()
			_ = reader.Close()
			program, input = nil, nil
			js.Global().Call("posteExit")
		}()
		return nil
	}))
	js.Global().Call("posteReady")
	select {}
}
