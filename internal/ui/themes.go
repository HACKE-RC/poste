package ui

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/lipgloss"
)

type Theme struct {
	ID, Name string
	// Background, text, secondary text, muted text, border, accent, star,
	// selection background, warning, sender, link, label, and bar surface.
	Colors [13]string
}

// Semantic roles use the upstream palettes; selection colors are chosen to
// retain readable text in a mail list. Sources are linked in the README.
var themes = []Theme{
	{"poste", "Poste", [13]string{"#181B20", "#E4E0D8", "#A4AAA5", "#727A80", "#30363B", "#B1C9AA", "#D7B879", "#29332F", "#E2A394", "#B1C9AA", "#96BDC4", "#D8AAA0", "#22272C"}},
	{"tokyo-night", "Tokyo Night", [13]string{"#1a1b26", "#c0caf5", "#a9b1d6", "#737aa2", "#292e42", "#7aa2f7", "#e0af68", "#283457", "#f7768e", "#9ece6a", "#7dcfff", "#bb9af7", "#24283b"}},
	{"tokyo-storm", "Tokyo Night Storm", [13]string{"#24283b", "#c0caf5", "#a9b1d6", "#737aa2", "#414868", "#7aa2f7", "#e0af68", "#364a82", "#f7768e", "#9ece6a", "#7dcfff", "#bb9af7", "#292e42"}},
	{"tokyo-moon", "Tokyo Night Moon", [13]string{"#222436", "#c8d3f5", "#a9b8e8", "#828bb8", "#444a73", "#82aaff", "#ffc777", "#2d3f76", "#ff757f", "#c3e88d", "#86e1fc", "#c099ff", "#2f334d"}},
	{"tokyo-day", "Tokyo Night Day", [13]string{"#e1e2e7", "#3760bf", "#6172b0", "#848cb5", "#b4b5b9", "#2e7de9", "#8c6c3e", "#b6c3e5", "#f52a65", "#587539", "#007197", "#9854f1", "#d0d5e3"}},
	{"dracula", "Dracula", [13]string{"#282a36", "#f8f8f2", "#bfbfbf", "#8b95b8", "#44475a", "#bd93f9", "#f1fa8c", "#44475a", "#ff5555", "#50fa7b", "#8be9fd", "#ff79c6", "#343746"}},
	{"catppuccin-mocha", "Catppuccin Mocha", [13]string{"#1e1e2e", "#cdd6f4", "#bac2de", "#9399b2", "#45475a", "#cba6f7", "#f9e2af", "#45475a", "#f38ba8", "#a6e3a1", "#89dceb", "#f5c2e7", "#313244"}},
	{"catppuccin-macchiato", "Catppuccin Macchiato", [13]string{"#24273a", "#cad3f5", "#b8c0e0", "#939ab7", "#494d64", "#c6a0f6", "#eed49f", "#494d64", "#ed8796", "#a6da95", "#8bd5ca", "#f5bde6", "#363a4f"}},
	{"catppuccin-frappe", "Catppuccin Frappé", [13]string{"#303446", "#c6d0f5", "#b5bfe2", "#949cbb", "#51576d", "#ca9ee6", "#e5c890", "#51576d", "#e78284", "#a6d189", "#81c8be", "#f4b8e4", "#414559"}},
	{"catppuccin-latte", "Catppuccin Latte", [13]string{"#eff1f5", "#4c4f69", "#5c5f77", "#6c6f85", "#bcc0cc", "#8839ef", "#8f6400", "#ccd0da", "#d20f39", "#317c19", "#087e91", "#a438af", "#e6e9ef"}},
	{"gruvbox-dark", "Gruvbox Dark", [13]string{"#282828", "#ebdbb2", "#bdae93", "#a89984", "#504945", "#b8bb26", "#fabd2f", "#504945", "#fb4934", "#b8bb26", "#8ec07c", "#d3869b", "#32302f"}},
	{"gruvbox-light", "Gruvbox Light", [13]string{"#fbf1c7", "#3c3836", "#665c54", "#7c6f64", "#d5c4a1", "#79740e", "#af3a03", "#ebdbb2", "#9d0006", "#79740e", "#427b58", "#8f3f71", "#f2e5bc"}},
	{"nord", "Nord", [13]string{"#2e3440", "#eceff4", "#d8dee9", "#a5b0c5", "#4c566a", "#88c0d0", "#ebcb8b", "#434c5e", "#bf616a", "#a3be8c", "#8fbcbb", "#b48ead", "#3b4252"}},
	{"one-dark", "One Dark", [13]string{"#282c34", "#abb2bf", "#9da5b4", "#828997", "#3e4452", "#61afef", "#e5c07b", "#3e4452", "#e06c75", "#98c379", "#56b6c2", "#c678dd", "#21252b"}},
	{"solarized-dark", "Solarized Dark", [13]string{"#002b36", "#93a1a1", "#839496", "#839496", "#073642", "#2aa198", "#b58900", "#073642", "#dc322f", "#859900", "#2aa198", "#d33682", "#073642"}},
	{"solarized-light", "Solarized Light", [13]string{"#fdf6e3", "#586e75", "#657b83", "#657b83", "#eee8d5", "#268bd2", "#946e00", "#eee8d5", "#dc322f", "#657b00", "#16877f", "#c12f73", "#eee8d5"}},
}

type paletteStyles struct {
	theme                                                       Theme
	ink, paper, secondary, muted, line, sage, brass, selectedBG lipgloss.Color
	senderColor, linkColor, labelColor, barBG                   lipgloss.Color
	accent, sender, link, label, quiet, normal, strong, warning lipgloss.Style
	html                                                        atomic.Pointer[htmlPaints]
}

var activePalette atomic.Pointer[paletteStyles]

func init() { _ = SetTheme("poste") }

func Themes() []Theme             { return append([]Theme(nil), themes...) }
func themeStyles() *paletteStyles { return activePalette.Load() }

func SetTheme(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	aliases := map[string]string{"catppuccin": "catppuccin-mocha", "catpuccin": "catppuccin-mocha", "gruvbox": "gruvbox-dark", "tokyonight": "tokyo-night"}
	if alias, ok := aliases[id]; ok {
		id = alias
	}
	for _, theme := range themes {
		if theme.ID != id {
			continue
		}
		c := theme.Colors
		p := &paletteStyles{theme: theme, ink: lipgloss.Color(c[0]), paper: lipgloss.Color(c[1]), secondary: lipgloss.Color(c[2]), muted: lipgloss.Color(c[3]), line: lipgloss.Color(c[4]), sage: lipgloss.Color(c[5]), brass: lipgloss.Color(c[6]), selectedBG: lipgloss.Color(c[7])}
		p.senderColor, p.linkColor, p.labelColor, p.barBG = lipgloss.Color(c[9]), lipgloss.Color(c[10]), lipgloss.Color(c[11]), lipgloss.Color(c[12])
		p.sender = lipgloss.NewStyle().Foreground(p.senderColor)
		p.link = lipgloss.NewStyle().Foreground(p.linkColor)
		p.label = lipgloss.NewStyle().Foreground(p.labelColor)
		p.accent = lipgloss.NewStyle().Foreground(p.sage)
		p.quiet = lipgloss.NewStyle().Foreground(p.muted)
		p.normal = lipgloss.NewStyle().Foreground(p.paper)
		p.strong = p.normal.Bold(true)
		p.warning = lipgloss.NewStyle().Foreground(lipgloss.Color(c[8]))
		activePalette.Store(p)
		return nil
	}
	return fmt.Errorf("unknown theme %q; use --list-themes", id)
}
