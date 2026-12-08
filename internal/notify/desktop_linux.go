//go:build linux

package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
		job.ActionToken, err = saveActivation(ctx, directory, *notification.Action)
		if err != nil {
			return err
		}
		job.Notification.Action = nil
	}
	defer func() {
		if result != nil && job.ActionToken != "" {
			_ = removeTarget(directory, job.ActionToken)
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
	err = withLock(ctx, directory, "listener-jobs", func() error { return queueListenerJob(path, job) })
	if err != nil {
		return err
	}
	defer os.Remove(path)
	listener, acks, err := spawnListener(token)
	if err != nil {
		return err
	}
	defer acks.Close()
	if err := awaitDeliveryAck(ctx, acks); err != nil {
		_ = listener.Process.Kill()
		_ = listener.Wait()
		return err
	}
	go func() { _ = listener.Wait() }()
	return nil
}

// queueListenerJob stores job for the listener about to be spawned, after
// dropping jobs that no listener claimed within a minute.
func queueListenerJob(path string, job listenerJob) error {
	files, err := stateFiles(filepath.Dir(path), "delivery")
	if err != nil {
		return err
	}
	active := 0
	for _, file := range files {
		info, err := file.entry.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if time.Since(info.ModTime()) > time.Minute {
			_ = os.Remove(file.path)
		} else {
			active++
		}
	}
	if active >= maxDeliveryReceipts {
		return errors.New("too many pending notification listeners")
	}
	return atomicJSON(path, job)
}

// spawnListener starts the detached listener process and returns the read end
// of the acknowledgement pipe that the child sees as FD 3.
func spawnListener(token string) (*exec.Cmd, *os.File, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	// Only the child may keep the write end, or its exit would not end the read.
	defer write.Close()
	command := exec.Command(executable, "--notification-listen", token)
	command.ExtraFiles = []*os.File{write}
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		read.Close()
		return nil, nil, err
	}
	return command, read, nil
}

// awaitDeliveryAck waits until the listener reports that the desktop accepted
// the notification.
func awaitDeliveryAck(ctx context.Context, pipe io.Reader) error {
	acks := make(chan deliveryAck, 1)
	go func() {
		var ack deliveryAck
		if err := json.NewDecoder(pipe).Decode(&ack); err != nil {
			ack.Error = "desktop notification listener did not acknowledge delivery"
		}
		acks <- ack
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case ack := <-acks:
		if ack.Error != "" {
			return errors.New(ack.Error)
		}
		if ack.ID == 0 {
			return errors.New("desktop returned an invalid notification ID")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errors.New("desktop notification delivery timed out")
	}
}

// Listen implements the internal --notification-listen TOKEN entrypoint. It must
// be dispatched before the CLI accesses accounts or starts a Bubble Tea program.
// FD 3 is a private acknowledgement pipe supplied by Deliver, never a log stream.
func Listen(ctx context.Context, token string) (result error) {
	ackPipe, err := openAckPipe()
	if err != nil {
		return err
	}
	defer ackPipe.Close()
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
	job, err := claimListenerJob(directory, token)
	if err != nil {
		return err
	}
	keepTarget := false
	defer func() {
		if !keepTarget && job.ActionToken != "" {
			_ = removeTarget(directory, job.ActionToken)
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
	id, owner, err := showNotification(ctx, connection, directory, job)
	if err != nil {
		return err
	}
	if job.Notification.Key != "" {
		if err := completeReceipt(ctx, directory, job.Notification.Key, id); err != nil {
			return err
		}
	}
	if err := json.NewEncoder(ackPipe).Encode(deliveryAck{ID: id}); err != nil {
		return err
	}
	acknowledged = true
	_ = ackPipe.Close()
	if !awaitDefaultAction(ctx, signals, id, owner, job.ActionToken != "") {
		return nil
	}
	keepTarget = true
	return activateClick(ctx, directory, job.ActionToken)
}

func openAckPipe() (*os.File, error) {
	pipe := os.NewFile(3, "notification-ack")
	if pipe == nil {
		return nil, errors.New("notification listener requires its private acknowledgement pipe")
	}
	info, err := pipe.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		pipe.Close()
		return nil, errors.New("notification listener requires its private acknowledgement pipe")
	}
	return pipe, nil
}

// claimListenerJob loads the job Deliver queued under token and deletes it, so
// the token cannot start a second listener.
func claimListenerJob(directory, token string) (listenerJob, error) {
	var job listenerJob
	path, err := tokenPath(directory, "delivery", token)
	if err != nil {
		return job, err
	}
	if err := readJSON(path, &job); err != nil {
		return job, err
	}
	if !time.Now().Before(job.Expires) || job.Expires.After(time.Now().Add(activationLifetime+time.Minute)) {
		return job, errors.New("notification listener token has expired")
	}
	return job, os.Remove(path)
}

// showNotification asks the desktop to display job. It returns the desktop's
// notification ID and the bus name that issued it, which together identify the
// signals belonging to this notification.
func showNotification(ctx context.Context, connection *dbus.Conn, directory string, job listenerJob) (uint32, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := connection.AddMatchSignalContext(ctx,
		dbus.WithMatchSender(notificationBus),
		dbus.WithMatchInterface(notificationBus),
		dbus.WithMatchObjectPath(notificationPath),
	)
	if err != nil {
		return 0, "", err
	}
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
			return 0, "", err
		}
		actions = []string{"default", "Open in Poste"}
	}
	shown := connection.Object(notificationBus, notificationPath).CallWithContext(ctx, notificationBus+".Notify", 0,
		"Poste", uint32(0), "mail-unread",
		plain(job.Notification.Summary), html.EscapeString(plain(job.Notification.Body)),
		actions, hints, int32(-1),
	)
	var id uint32
	if err := shown.Store(&id); err != nil {
		return 0, "", fmt.Errorf("desktop notification: %w", err)
	}
	if id == 0 {
		return 0, "", errors.New("desktop returned an invalid notification ID")
	}
	named := connection.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, notificationBus)
	var owner string
	if err := named.Store(&owner); err != nil {
		return 0, "", err
	}
	return id, owner, nil
}

// awaitDefaultAction reports whether the user clicked notification id before
// it was closed or ctx expired. Without a click target the click is ignored
// and only closing ends the wait.
func awaitDefaultAction(ctx context.Context, signals <-chan *dbus.Signal, id uint32, owner string, clickable bool) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case signal, ok := <-signals:
			if !ok {
				return false
			}
			if signal.Sender != owner || signal.Path != notificationPath || len(signal.Body) != 2 {
				continue
			}
			if messageID, ok := signal.Body[0].(uint32); !ok || messageID != id {
				continue
			}
			switch signal.Name {
			case notificationBus + ".ActionInvoked":
				if action, ok := signal.Body[1].(string); ok && action == "default" && clickable {
					return true
				}
			case notificationBus + ".NotificationClosed":
				return false
			}
		}
	}
}

func activateClick(ctx context.Context, directory, token string) error {
	running, err := requestOpen(ctx, directory, token)
	if err != nil || running {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	return launchTerminal(executable, token)
}

// No shell or command-string interpolation: only installed terminal executables
// with fixed argv conventions. Neither sender data nor account IDs enter argv.
func launchTerminal(executable, token string) error {
	candidates := []struct {
		name string
		args []string
	}{
		{"x-terminal-emulator", []string{"-e"}},
		{"kitty", nil},
		{"foot", nil},
		{"wezterm", []string{"start", "--"}},
		{"gnome-terminal", []string{"--"}},
		{"konsole", []string{"-e"}},
		{"alacritty", []string{"-e"}},
		{"xterm", []string{"-e"}},
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate.name)
		if err != nil {
			continue
		}
		args := append(candidate.args, executable, "--open-message", token)
		command := exec.Command(path, args...)
		command.Stdin, command.Stdout, command.Stderr = nil, nil, nil
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := command.Start(); err != nil {
			continue
		}
		_ = command.Process.Release()
		return nil
	}
	return fmt.Errorf("no supported terminal installed; open Poste to read the notification")
}
