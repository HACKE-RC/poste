package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

const notificationBus = "org.freedesktop.Notifications"
const notificationPath = dbus.ObjectPath("/org/freedesktop/Notifications")

type listenerJob struct {
	Notification Notification `json:"notification"`
	ActionToken  string       `json:"action_token,omitempty"`
	Expires      time.Time    `json:"expires"`
}

type deliveryAck struct {
	ID    uint32 `json:"id"`
	Error string `json:"error,omitempty"`
}

// Deliver reports success only after the desktop server accepts the notification.
// A small headless listener owns the DBus connection so clicking remains possible
// after the sending TUI exits. Its lifetime is bounded to 24 hours; no terminal is
// launched unless the desktop emits an actual ActionInvoked signal.
func Deliver(ctx context.Context, notification Notification) error {
	directory, err := privateDirectory("")
	if err != nil {
		return err
	}
	if notification.Key == "" {
		return startListener(ctx, directory, notification)
	}
	return withLock(ctx, directory, deliveryLock(notification.Key), func() error {
		delivered, err := reserveReceipt(ctx, directory, notification.Key)
		if err != nil || delivered {
			return err
		}
		if err := startListener(ctx, directory, notification); err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return errors.Join(err, releaseReservation(cleanupCtx, directory, notification.Key))
		}
		return nil
	})
}

func startListener(ctx context.Context, directory string, notification Notification) (result error) {
	job := listenerJob{Notification: notification, Expires: time.Now().Add(activationLifetime)}
	if notification.Action != nil {
		var err error
		job.ActionToken, err = saveActivation(directory, *notification.Action)
		if err != nil {
			return err
		}
		job.Notification.Action = nil
	}
	defer func() {
		if result != nil && job.ActionToken != "" {
			targetPath, _ := tokenPath(directory, "target", job.ActionToken)
			_ = os.Remove(targetPath)
		}
	}()
	token, err := newToken()
	if err != nil {
		return err
	}
	path, err := tokenPath(directory, "delivery", token)
	if err != nil {
		return err
	}
	if err := withLock(ctx, directory, "listener-jobs", func() error {
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			return err
		}
		active := 0
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), "delivery-") || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			name := filepath.Join(filepath.Dir(path), entry.Name())
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if time.Since(info.ModTime()) > time.Minute {
				_ = os.Remove(name)
			} else {
				active++
			}
		}
		if active >= maxDeliveryReceipts {
			return errors.New("too many pending notification listeners")
		}
		return atomicJSON(path, job)
	}); err != nil {
		return err
	}
	defer os.Remove(path)
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer read.Close()
	command := exec.Command(executable, "--notification-listen", token)
	command.ExtraFiles = []*os.File{write}
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		write.Close()
		return err
	}
	write.Close()
	acks := make(chan deliveryAck, 1)
	go func() {
		var ack deliveryAck
		if err := json.NewDecoder(read).Decode(&ack); err != nil {
			ack.Error = "desktop notification listener did not acknowledge delivery"
		}
		acks <- ack
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case ack := <-acks:
		if ack.Error != "" {
			result = errors.New(ack.Error)
		} else if ack.ID == 0 {
			result = errors.New("desktop returned an invalid notification ID")
		}
	case <-ctx.Done():
		result = ctx.Err()
	case <-timer.C:
		result = errors.New("desktop notification delivery timed out")
	}
	if result != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return result
	}
	go func() { _ = command.Wait() }()
	return nil
}

// Listen implements the internal --notification-listen TOKEN entrypoint. It must
// be dispatched before the CLI accesses accounts or starts a Bubble Tea program.
// FD 3 is a private acknowledgement pipe supplied by Deliver, never a log stream.
func Listen(ctx context.Context, token string) (result error) {
	ackPipe := os.NewFile(3, "notification-ack")
	if ackPipe == nil {
		return errors.New("notification listener requires its private acknowledgement pipe")
	}
	defer ackPipe.Close()
	info, err := ackPipe.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return errors.New("notification listener requires its private acknowledgement pipe")
	}
	acknowledged := false
	defer func() {
		if !acknowledged && result != nil {
			_ = json.NewEncoder(ackPipe).Encode(deliveryAck{Error: result.Error()})
		}
	}()
	directory, err := privateDirectory("")
	if err != nil {
		return err
	}
	path, err := tokenPath(directory, "delivery", token)
	if err != nil {
		return err
	}
	var job listenerJob
	if err := readJSON(path, &job); err != nil {
		return err
	}
	if !time.Now().Before(job.Expires) || job.Expires.After(time.Now().Add(activationLifetime+time.Minute)) {
		return errors.New("notification listener token has expired")
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	keepTarget := false
	defer func() {
		if !keepTarget && job.ActionToken != "" {
			targetPath, _ := tokenPath(directory, "target", job.ActionToken)
			_ = os.Remove(targetPath)
		}
	}()
	ctx, cancel := context.WithDeadline(ctx, job.Expires)
	defer cancel()
	connection, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("desktop notification bus: %w", err)
	}
	defer connection.Close()
	signals := make(chan *dbus.Signal, 16)
	connection.Signal(signals)
	defer connection.RemoveSignal(signals)
	callCtx, callCancel := context.WithTimeout(ctx, 10*time.Second)
	defer callCancel()
	if err := connection.AddMatchSignalContext(callCtx, dbus.WithMatchSender(notificationBus), dbus.WithMatchInterface(notificationBus), dbus.WithMatchObjectPath(notificationPath)); err != nil {
		return err
	}
	var id uint32
	hints := map[string]dbus.Variant{
		"category":       dbus.MakeVariant("email.arrived"),
		"suppress-sound": dbus.MakeVariant(!job.Notification.Sound),
		"urgency":        dbus.MakeVariant(byte(1)),
	}
	if job.Notification.Sound {
		hints["sound-name"] = dbus.MakeVariant("message-new-email")
	}
	actions := []string{}
	if job.ActionToken != "" {
		if _, err := loadActivation(directory, job.ActionToken); err != nil {
			return err
		}
		actions = []string{"default", "Open in Poste"}
	}
	object := connection.Object(notificationBus, notificationPath)
	if err := object.CallWithContext(callCtx, notificationBus+".Notify", 0, "Poste", uint32(0), "mail-unread", plain(job.Notification.Summary), html.EscapeString(plain(job.Notification.Body)), actions, hints, int32(-1)).Store(&id); err != nil {
		return fmt.Errorf("desktop notification: %w", err)
	}
	if id == 0 {
		return errors.New("desktop returned an invalid notification ID")
	}
	var owner string
	if err := connection.BusObject().CallWithContext(callCtx, "org.freedesktop.DBus.GetNameOwner", 0, notificationBus).Store(&owner); err != nil {
		return err
	}
	ack := deliveryAck{ID: id}
	if job.Notification.Key != "" {
		if err := completeReceipt(ctx, directory, job.Notification.Key, id); err != nil {
			return err
		}
	}
	if err := json.NewEncoder(ackPipe).Encode(ack); err != nil {
		return err
	}
	acknowledged = true
	_ = ackPipe.Close()
	for {
		select {
		case <-ctx.Done():
			return nil
		case signal, ok := <-signals:
			if !ok {
				return nil
			}
			if signal.Sender != owner || signal.Path != notificationPath || len(signal.Body) != 2 {
				continue
			}
			messageID, ok := signal.Body[0].(uint32)
			if !ok || messageID != id {
				continue
			}
			switch signal.Name {
			case notificationBus + ".ActionInvoked":
				if action, ok := signal.Body[1].(string); ok && action == "default" && job.ActionToken != "" {
					keepTarget = true
					return activateClick(ctx, directory, job.ActionToken)
				}
			case notificationBus + ".NotificationClosed":
				return nil
			}
		}
	}
}
