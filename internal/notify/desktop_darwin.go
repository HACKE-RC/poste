//go:build darwin

package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const darwinOsascriptPath = "/usr/bin/osascript"

// Deliver displays a native macOS desktop notification via terminal-notifier
// when installed on PATH (supporting click-to-open), falling back to osascript.
func Deliver(ctx context.Context, notification Notification) error {
	directory, err := privateDirectory("")
	if err != nil {
		return err
	}
	if notification.Key == "" {
		return deliverDarwin(ctx, directory, notification)
	}
	return withLock(ctx, directory, deliveryLock(notification.Key), func() error {
		delivered, err := reserveReceipt(ctx, directory, notification.Key)
		if err != nil || delivered {
			return err
		}
		if err := deliverDarwin(ctx, directory, notification); err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return errors.Join(err, releaseReservation(cleanupCtx, directory, notification.Key))
		}
		return completeReceipt(ctx, directory, notification.Key, 1)
	})
}

func deliverDarwin(ctx context.Context, directory string, notification Notification) (result error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if notifierPath, err := exec.LookPath("terminal-notifier"); err == nil {
		var actionToken string
		if notification.Action != nil {
			actionToken, err = saveActivation(ctx, directory, *notification.Action)
			if err != nil {
				return err
			}
			defer func() {
				if result != nil && actionToken != "" {
					_ = removeTarget(directory, actionToken)
				}
			}()
		}
		executable, err := os.Executable()
		if err != nil {
			executable = "poste"
		}
		args := darwinTerminalNotifierArgs(notification, executable, actionToken)
		out, err := exec.CommandContext(runCtx, notifierPath, args...).CombinedOutput()
		if err != nil {
			return formatDarwinCommandError("terminal-notifier", err, out)
		}
		return nil
	}

	args := darwinOsascriptArgs(notification)
	out, err := exec.CommandContext(runCtx, darwinOsascriptPath, args...).CombinedOutput()
	if err != nil {
		return formatDarwinCommandError("osascript", err, out)
	}
	return nil
}

func formatDarwinCommandError(tool string, err error, output []byte) error {
	detail := strings.TrimSpace(string(output))
	if detail == "" {
		return fmt.Errorf("desktop notification (%s): %w", tool, err)
	}
	return fmt.Errorf("desktop notification (%s): %w: %s", tool, err, detail)
}

// Listen is not used on macOS because notifications are delivered directly
// without a background D-Bus listener.
func Listen(context.Context, string) error {
	return errors.New("desktop notification listener is not used on macOS")
}
