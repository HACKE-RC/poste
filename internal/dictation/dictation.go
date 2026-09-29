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

func Record(ctx context.Context, stop <-chan struct{}, ready func()) (string, error) {
	return RecordWithOptions(ctx, stop, ready, RecordOptions{})
}

// RecordWithOptions is Record with per-recording Voxtype options.
func RecordWithOptions(ctx context.Context, stop <-chan struct{}, ready func(), options RecordOptions) (string, error) {
	return recordWithOptions(ctx, stop, ready, options)
}

// Record starts one Voxtype file-mode recording, waits until stop is closed,
// and returns the completed transcript. The ready callback is invoked exactly
// once after Voxtype reports that recording has started.
func recordWithOptions(ctx context.Context, stop <-chan struct{}, ready func(), options RecordOptions) (string, error) {
	if ctx == nil {
		return "", errors.New("dictation: nil context")
	}

	binary, err := exec.LookPath(voxtypeCommand)
	if err != nil {
		return "", fmt.Errorf("voxtype is not installed or not on PATH; install Voxtype and start its daemon: %w", err)
	}

	state, err := status(ctx, binary)
	if err != nil {
		return "", err
	}
	if state != "idle" {
		return "", daemonStateError(state)
	}

	directory, transcriptPath, err := newTranscriptPath()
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

	// The start command only signals the daemon. Do not report readiness until
	// the daemon's public status says recording, otherwise a fast stop can be
	// lost before audio capture has started.
	startCtx, cancelStart := context.WithTimeout(ctx, startAckTimeout)
	args := []string{"record", "start", "--file=" + transcriptPath}
	if strings.TrimSpace(options.Model) != "" {
		args = append(args, "--model="+strings.TrimSpace(options.Model))
	}
	_, startErr := run(startCtx, binary, args...)
	cancelStart()
	if startErr != nil {
		safeErr := abortStartupAndAwait(binary)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(startRecordingError(startErr), safeErr)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", startRecordingError(startErr)
	}

	if err := waitForRecording(ctx, binary); err != nil {
		var busy daemonBusyError
		if errors.As(err, &busy) {
			return "", err
		}
		if ctx.Err() != nil {
			safeErr := abortStartupAndAwait(binary)
			if safeErr != nil {
				cleanupPath = false
				return "", errors.Join(ctx.Err(), safeErr)
			}
			return "", ctx.Err()
		}
		safeErr := abortStartupAndAwait(binary)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(err, safeErr)
		}
		return "", err
	}
	if ready != nil {
		ready()
	}

	select {
	case <-stop:
	case <-ctx.Done():
		safeErr := abortAndAwait(binary)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(ctx.Err(), safeErr)
		}
		return "", ctx.Err()
	}

	stopCtx, cancelStop := context.WithTimeout(ctx, commandTimeout)
	_, stopErr := run(stopCtx, binary, "record", "stop")
	cancelStop()
	if stopErr != nil {
		// A stop signal may have reached the daemon before its CLI process
		// reported an error. Cancel and wait before removing our path.
		safeErr := abortAndAwait(binary)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(stopErr, safeErr)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("stop Voxtype recording: %w", stopErr)
	}

	transcribeCtx, cancelTranscribe := context.WithTimeout(ctx, options.timeout())
	state, err = waitForIdle(transcribeCtx, binary)
	cancelTranscribe()
	if err != nil {
		safeErr := abortAndAwait(binary)
		if safeErr != nil {
			cleanupPath = false
			return "", errors.Join(err, safeErr)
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
		// Voxtype 0.5.5 deliberately writes no file for no speech or a
		// recording shorter than its minimum duration.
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

func status(ctx context.Context, binary string) (string, error) {
	statusCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	output, err := run(statusCtx, binary, "status", "--format", "json")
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

func waitForRecording(ctx context.Context, binary string) error {
	deadline := time.NewTimer(startAckTimeout)
	defer deadline.Stop()
	for {
		state, err := status(ctx, binary)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch state {
		case "recording":
			return nil
		case "idle":
			// The start signal is asynchronous; keep waiting for its ack.
		case "stopped":
			return errors.New("Voxtype daemon stopped before recording started; start the daemon and try again")
		case "transcribing", "streaming":
			return daemonStateError(state)
		default:
			return daemonStateError(state)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("timed out waiting for Voxtype to acknowledge recording; check the daemon and audio setup")
		case <-time.After(pollInterval):
		}
	}
}

func waitForIdle(ctx context.Context, binary string) (string, error) {
	for {
		state, err := status(ctx, binary)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", err
		}
		if state == "idle" || state == "stopped" {
			return state, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

func cancelRecording(binary string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	_, err := run(ctx, binary, "record", "cancel")
	return err
}

func waitForSafeStop(binary string) error {
	ctx, cancel := context.WithTimeout(context.Background(), cancelAckTimeout)
	defer cancel()
	_, err := waitForIdle(ctx, binary)
	return err
}

func abortAndAwait(binary string) error {
	cancelErr := cancelOwnRecording(binary)
	safeErr := waitForSafeStop(binary)
	return errors.Join(cancelErr, safeErr)
}

// cancelOwnRecording avoids sending cancel to an idle daemon after a start
// command failed before reaching it. The caller has already established that
// this operation owned the recording whenever a busy state is observed.
func cancelOwnRecording(binary string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	state, err := status(ctx, binary)
	if err != nil {
		return err
	}
	switch state {
	case "recording", "transcribing", "streaming":
		return cancelRecording(binary)
	default:
		return nil
	}
}

func abortStartupAndAwait(binary string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	state, err := status(ctx, binary)
	if err != nil {
		return err
	}
	if state == "recording" {
		if err := cancelRecording(binary); err != nil {
			return err
		}
	}
	return waitForSafeStop(binary)
}

func run(ctx context.Context, binary string, args ...string) ([]byte, error) {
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
