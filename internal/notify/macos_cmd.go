package notify

import "strings"

// darwinTerminalNotifierArgs builds the argv slice for terminal-notifier.
// Plain text sanitization is applied to summary and body, and -execute is only
// attached when an activation token is provided.
func darwinTerminalNotifierArgs(notification Notification, executable, actionToken string) []string {
	title := plain(notification.Summary)
	if title == "" {
		title = "Poste"
	}
	body := plain(notification.Body)
	if body == "" {
		body = " "
	}
	args := []string{
		"-title", title,
		"-message", body,
		"-group", "poste",
	}
	if notification.Sound {
		args = append(args, "-sound", "default")
	}
	if actionToken != "" {
		args = append(args, "-execute", darwinExecuteCommand(executable, actionToken))
	}
	return args
}

func darwinExecuteCommand(executable, actionToken string) string {
	if strings.TrimSpace(executable) == "" {
		executable = "poste"
	}
	return posixShellQuote(executable) + " --open-message " + posixShellQuote(actionToken)
}

// darwinOsascriptArgs builds the argv slice for /usr/bin/osascript using an
// `on run argv` handler so untrusted notification text is passed as argv
// elements rather than interpolated into AppleScript source.
func darwinOsascriptArgs(notification Notification) []string {
	title := plain(notification.Summary)
	if title == "" {
		title = "Poste"
	}
	body := plain(notification.Body)
	script := `display notification (item 2 of argv) with title (item 1 of argv)`
	if notification.Sound {
		script += ` sound name "default"`
	}
	return []string{
		"-e", "on run argv",
		"-e", script,
		"-e", "end run",
		"--",
		title,
		body,
	}
}

func posixShellQuote(value string) string {
	if value == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(value); i++ {
		c := value[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		isPunct := c == '_' || c == '.' || c == '/' || c == ':' || c == '-'
		if !isLower && !isUpper && !isDigit && !isPunct {
			safe = false
			break
		}
	}
	if safe {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
