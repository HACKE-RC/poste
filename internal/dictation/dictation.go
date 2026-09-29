// Package dictation adapts Voxtype's daemon control interface to a single
// cancellable dictation recording.
package dictation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	voxtypeCommand       = "voxtype"
	commandTimeout       = 5 * time.Second
	startAckTimeout      = 10 * time.Second
	transcriptionTimeout = 2 * time.Minute
	cancelAckTimeout     = 15 * time.Second
	pollInterval         = 100 * time.Millisecond
)

type RecordOptions struct {
	Model                string
	TranscriptionTimeout time.Duration
}

func (o RecordOptions) timeout() time.Duration {
	if o.TranscriptionTimeout < 15*time.Second || o.TranscriptionTimeout > 5*time.Minute {
		return transcriptionTimeout
	}
	return o.TranscriptionTimeout
}

// Record starts one Voxtype file-mode recording, waits until stop is closed,
// and returns the completed transcript. The ready callback is invoked exactly
// once after Voxtype reports that recording has started.
func Record(ctx context.Context, stop <-chan struct{}, ready func(), options RecordOptions) (string, error) {
	if ctx == nil {
		return "", errors.New("dictation: nil context")
	}
	binary, err := exec.LookPath(voxtypeCommand)
	if err != nil {
		return "", fmt.Errorf("voxtype is not installed or not on PATH; install Voxtype and start its daemon: %w", err)
	}
	return recordWithDeps(ctx, stop, ready, options, productionDeps(binary))
}

// recordDeps is deliberately per-recording rather than a package-level hook.
// Besides keeping tests deterministic, that makes all command ownership and
// timeout decisions local to one recording.
type recordDeps struct {
	binary               string
	run                  func(context.Context, string, ...string) ([]byte, error)
	newTranscriptPath    func() (string, string, error)
	now                  func() time.Time
	after                func(time.Duration) <-chan time.Time
	commandTimeout       time.Duration
	startAckTimeout      time.Duration
	transcriptionTimeout func(RecordOptions) time.Duration
	cancelAckTimeout     time.Duration
	pollInterval         time.Duration
}

func productionDeps(binary string) recordDeps {
	return recordDeps{
		binary:               binary,
		run:                  runCommand,
		now:                  time.Now,
		after:                time.After,
		commandTimeout:       commandTimeout,
		startAckTimeout:      startAckTimeout,
		transcriptionTimeout: func(options RecordOptions) time.Duration { return options.timeout() },
		cancelAckTimeout:     cancelAckTimeout,
		pollInterval:         pollInterval,
	}
}

func (d recordDeps) withDefaults() recordDeps {
	if d.run == nil {
		d.run = runCommand
	}
	if d.newTranscriptPath == nil {
		d.newTranscriptPath = newTranscriptPath
	}
	if d.now == nil {
		d.now = time.Now
	}
	if d.after == nil {
		d.after = time.After
	}
	if d.commandTimeout <= 0 {
		d.commandTimeout = commandTimeout
	}
	if d.startAckTimeout <= 0 {
		d.startAckTimeout = startAckTimeout
	}
	if d.transcriptionTimeout == nil {
		d.transcriptionTimeout = func(options RecordOptions) time.Duration { return options.timeout() }
	}
	if d.cancelAckTimeout <= 0 {
		d.cancelAckTimeout = cancelAckTimeout
	}
	if d.pollInterval <= 0 {
		d.pollInterval = pollInterval
	}
	return d
}

func recordWithDeps(ctx context.Context, stop <-chan struct{}, ready func(), options RecordOptions, deps recordDeps) (string, error) {
	if ctx == nil {
		return "", errors.New("dictation: nil context")
	}
	deps = deps.withDefaults()
	if deps.binary == "" {
		return "", errors.New("dictation: Voxtype binary is not configured")
	}

	state, err := status(ctx, deps)
	if err != nil {
		return "", err
	}
	if state != "idle" {
		return "", daemonStateError(state)
	}

	directory, transcriptPath, err := deps.newTranscriptPath()
	if err != nil {
		return "", fmt.Errorf("create private Voxtype transcript: %w", err)
	}
	// Keep the path if cancellation cannot be acknowledged. Removing it while
	// Voxtype may still be writing would allow a later recording to target a
	// reused path.
	cleanupPath := true
	defer func() {
		if cleanupPath {
			_ = os.RemoveAll(directory)
		}
	}()

	args := []string{"record", "start", "--file=" + transcriptPath}
	if strings.TrimSpace(options.Model) != "" {
		args = append(args, "--model="+strings.TrimSpace(options.Model))
	}

	// A release while the start signal is still in flight must interrupt the
	// client process, but we still inspect daemon state before deciding that
	// cleanup is safe.
	startParent, cancelStartParent := contextWithStop(ctx, stop)
	startCtx, cancelStart := context.WithTimeout(startParent, deps.commandTimeout)
	_, startErr := deps.run(startCtx, deps.binary, args...)
	cancelStart()
	cancelStartParent()
	if startErr != nil {
		safeErr := abortStartupAndAwait(deps)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(startRecordingError(startErr), safeErr)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if stopClosed(stop) {
			return "", nil
		}
		return "", startRecordingError(startErr)
	}

	stopBeforeAck, err := waitForRecording(ctx, stop, deps)
	if err != nil {
		safeErr := abortStartupAndAwait(deps)
		if safeErr != nil {
			cleanupPath = false
			if ctx.Err() != nil {
				return "", errors.Join(ctx.Err(), safeErr)
			}
			return "", errors.Join(err, safeErr)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if stopBeforeAck {
			return "", nil
		}
		return "", err
	}
	if stopBeforeAck || stopClosed(stop) {
		safeErr := abortAndAwait(deps)
		if safeErr != nil {
			cleanupPath = false
			return "", safeErr
		}
		return "", nil
	}
	if ready != nil {
		ready()
	}

	select {
	case <-stop:
	case <-ctx.Done():
		safeErr := abortAndAwait(deps)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(ctx.Err(), safeErr)
		}
		return "", ctx.Err()
	}

	stopCtx, cancelStop := context.WithTimeout(ctx, deps.commandTimeout)
	_, stopErr := deps.run(stopCtx, deps.binary, "record", "stop")
	cancelStop()
	if stopErr != nil {
		// A stop signal may have reached the daemon before its CLI process
		// reported an error. Cancel and wait before removing our path.
		safeErr := abortAndAwait(deps)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(stopErr, safeErr)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("stop Voxtype recording: %w", stopErr)
	}

	state, err = waitForIdle(ctx, deps, deps.transcriptionTimeout(options))
	if err != nil {
		safeErr := abortAndAwait(deps)
		if safeErr != nil {
			cleanupPath = false
			wrappedErr := fmt.Errorf("wait for Voxtype transcription: %w", err)
			return "", errors.Join(wrappedErr, safeErr)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("wait for Voxtype transcription: %w", err)
	}
	if state == "stopped" {
		return "", errors.New("Voxtype daemon stopped while transcribing; restart the daemon and try again")
	}

	contents, err := os.ReadFile(transcriptPath)
	if errors.Is(err, os.ErrNotExist) {
		// Voxtype deliberately writes no file for no speech or a recording
		// shorter than its minimum duration.
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read Voxtype transcript: %w", err)
	}
	return strings.TrimSpace(string(contents)), nil
}

type daemonBusyError struct {
	state string
}

func (e daemonBusyError) Error() string {
	return fmt.Sprintf("Voxtype daemon is busy (%s); wait for the current recording to finish", e.state)
}

func startRecordingError(err error) error {
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "unknown argument") ||
		strings.Contains(message, "unexpected argument") ||
		strings.Contains(message, "unrecognized option") ||
		strings.Contains(message, "invalid option") {
		return fmt.Errorf("installed Voxtype does not support --file output; install Voxtype 0.5.5 or newer: %w", err)
	}
	return fmt.Errorf("start Voxtype recording: %w", err)
}

func daemonStateError(state string) error {
	switch state {
	case "stopped":
		return errors.New("Voxtype daemon is stopped; start it before dictating")
	case "recording", "transcribing", "streaming":
		return daemonBusyError{state: state}
	default:
		return fmt.Errorf("Voxtype reported unsupported daemon state %q", state)
	}
}

func status(ctx context.Context, deps recordDeps) (string, error) {
	statusCtx, cancel := context.WithTimeout(ctx, deps.commandTimeout)
	output, err := deps.run(statusCtx, deps.binary, "status", "--format", "json")
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("query Voxtype status: %w; ensure the daemon is running and state_file is configured (for example, state_file = \"auto\")", err)
	}

	var response struct {
		Alt   string `json:"alt"`
		Class string `json:"class"`
	}
	if err := json.Unmarshal(output, &response); err != nil {
		return "", fmt.Errorf("parse Voxtype status: %w", err)
	}
	state := strings.TrimSpace(response.Alt)
	if state == "" {
		state = strings.TrimSpace(response.Class)
	}
	if state == "" {
		return "", errors.New("parse Voxtype status: response omitted alt/class")
	}
	return state, nil
}

func waitForRecording(ctx context.Context, stop <-chan struct{}, deps recordDeps) (bool, error) {
	deadline := deps.now().Add(deps.startAckTimeout)
	stopRequested := stopClosed(stop)
	for {
		if ctx.Err() != nil {
			return stopRequested, ctx.Err()
		}
		state, err := status(ctx, deps)
		if err != nil {
			if ctx.Err() != nil {
				return stopRequested, ctx.Err()
			}
			return stopRequested, err
		}
		switch state {
		case "recording":
			return stopRequested, nil
		case "idle":
			// The start signal is asynchronous; keep waiting for its ack.
		case "stopped":
			return stopRequested, errors.New("Voxtype daemon stopped before recording started; start the daemon and try again")
		case "transcribing", "streaming":
			return stopRequested, daemonStateError(state)
		default:
			return stopRequested, daemonStateError(state)
		}

		if !stopRequested && stopClosed(stop) {
			stopRequested = true
		}
		remaining := deadline.Sub(deps.now())
		if remaining <= 0 {
			return stopRequested, errors.New("timed out waiting for Voxtype to acknowledge recording; check the daemon and audio setup")
		}
		if deps.pollInterval < remaining {
			remaining = deps.pollInterval
		}
		timer := deps.after(remaining)
		if stopRequested {
			select {
			case <-ctx.Done():
				return stopRequested, ctx.Err()
			case <-timer:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return stopRequested, ctx.Err()
		case <-stop:
			stopRequested = true
		case <-timer:
		}
	}
}

func waitForIdle(ctx context.Context, deps recordDeps, timeout time.Duration) (string, error) {
	deadline := deps.now().Add(timeout)
	for {
		state, err := status(ctx, deps)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", err
		}
		if state == "idle" || state == "stopped" {
			return state, nil
		}
		remaining := deadline.Sub(deps.now())
		if remaining <= 0 {
			return "", context.DeadlineExceeded
		}
		if deps.pollInterval < remaining {
			remaining = deps.pollInterval
		}
		timer := deps.after(remaining)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer:
		}
	}
}

func cancelRecording(deps recordDeps) error {
	ctx, cancel := context.WithTimeout(context.Background(), deps.commandTimeout)
	defer cancel()
	_, err := deps.run(ctx, deps.binary, "record", "cancel")
	return err
}

func waitForSafeStop(deps recordDeps) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := waitForIdle(ctx, deps, deps.cancelAckTimeout)
	return err
}

func abortAndAwait(deps recordDeps) error {
	cancelErr := cancelOwnRecording(deps)
	safeErr := waitForSafeStop(deps)
	return errors.Join(cancelErr, safeErr)
}

// cancelOwnRecording avoids sending cancel to an idle daemon after a start
// command failed before reaching it. The caller has already established that
// this operation owned the recording whenever a busy state is observed.
func cancelOwnRecording(deps recordDeps) error {
	ctx, cancel := context.WithTimeout(context.Background(), deps.commandTimeout)
	defer cancel()
	state, err := status(ctx, deps)
	if err != nil {
		return err
	}
	switch state {
	case "recording", "transcribing", "streaming":
		return cancelRecording(deps)
	default:
		return nil
	}
}

func abortStartupAndAwait(deps recordDeps) error {
	ctx, cancel := context.WithTimeout(context.Background(), deps.commandTimeout)
	defer cancel()
	state, err := status(ctx, deps)
	if err != nil {
		return err
	}
	if state == "recording" {
		if err := cancelRecording(deps); err != nil {
			return err
		}
	}
	return waitForSafeStop(deps)
}

func contextWithStop(parent context.Context, stop <-chan struct{}) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if stop == nil {
		return ctx, cancel
	}
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func stopClosed(stop <-chan struct{}) bool {
	if stop == nil {
		return false
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func runCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, binary, args...)
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message != "" {
			return nil, fmt.Errorf("voxtype %s: %s: %w", strings.Join(args, " "), message, err)
		}
		return nil, fmt.Errorf("voxtype %s: %w", strings.Join(args, " "), err)
	}
	return output, nil
}

func newTranscriptPath() (directory, path string, err error) {
	directory, err = os.MkdirTemp("", "poste-dictation-")
	if err != nil {
		return "", "", err
	}
	path = filepath.Join(directory, "transcript.txt")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = os.RemoveAll(directory)
		return "", "", err
	}
	if err := file.Close(); err != nil {
		_ = os.RemoveAll(directory)
		return "", "", err
	}
	return directory, path, nil
}
