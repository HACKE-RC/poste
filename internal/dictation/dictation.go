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
	"runtime"
	"slices"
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

// daemonState is the state Voxtype reports through `voxtype status`.
type daemonState string

const (
	stateIdle         daemonState = "idle"
	stateRecording    daemonState = "recording"
	stateTranscribing daemonState = "transcribing"
	stateStreaming    daemonState = "streaming"
	stateStopped      daemonState = "stopped"
)

// Record starts one Voxtype file-mode recording, waits until stop is closed,
// and returns the completed transcript. The ready callback is invoked exactly
// once after Voxtype reports that recording has started.
func Record(ctx context.Context, stop <-chan struct{}, ready func(), options RecordOptions) (string, error) {
	if ctx == nil {
		return "", errors.New("dictation: nil context")
	}
	binary, err := exec.LookPath(voxtypeCommand)
	if err != nil {
		if runtime.GOOS == "darwin" {
			return "", errors.New("voice dictation requires Voxtype, which is not available on macOS")
		}
		return "", fmt.Errorf("voxtype is not installed or not on PATH; install Voxtype and start its daemon: %w", err)
	}
	return recordWithDeps(ctx, stop, ready, options, recordDeps{binary: binary})
}

// recordDeps is deliberately per-recording rather than a package-level hook.
// Besides keeping tests deterministic, that makes all command ownership and
// timeout decisions local to one recording. Unset fields take the production
// behavior.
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
	if d.commandTimeout <= 0 {
		d.commandTimeout = commandTimeout
	}
	if d.startAckTimeout <= 0 {
		d.startAckTimeout = startAckTimeout
	}
	if d.transcriptionTimeout == nil {
		d.transcriptionTimeout = RecordOptions.timeout
	}
	if d.cancelAckTimeout <= 0 {
		d.cancelAckTimeout = cancelAckTimeout
	}
	if d.pollInterval <= 0 {
		d.pollInterval = pollInterval
	}
	return d
}

// command runs one Voxtype subcommand under the per-command timeout.
func (d recordDeps) command(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, d.commandTimeout)
	defer cancel()
	return d.run(ctx, d.binary, args...)
}

// pollTimer waits for the next status poll using a reusable timer when no
// custom after hook was injected. It reports false once deadline has passed.
func (d recordDeps) pollTimer(deadline time.Time, reusable **time.Timer) (<-chan time.Time, bool) {
	remaining := deadline.Sub(d.now())
	if remaining <= 0 {
		return nil, false
	}
	wait := min(d.pollInterval, remaining)
	if d.after != nil {
		return d.after(wait), true
	}
	if *reusable == nil {
		*reusable = time.NewTimer(wait)
	} else {
		if !(*reusable).Stop() {
			select {
			case <-(*reusable).C:
			default:
			}
		}
		(*reusable).Reset(wait)
	}
	return (*reusable).C, true
}

func recordWithDeps(ctx context.Context, stop <-chan struct{}, ready func(), options RecordOptions, deps recordDeps) (string, error) {
	deps = deps.withDefaults()
	state, err := status(ctx, deps)
	if err != nil {
		return "", err
	}
	if state != stateIdle {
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
	abort := func(settle func(recordDeps) error) error {
		safeErr := settle(deps)
		if safeErr != nil {
			cleanupPath = false
		}
		return safeErr
	}

	if err := startRecording(ctx, stop, transcriptPath, options, deps); err != nil {
		err = startRecordingError(err)
		if safeErr := abort(abortStartupAndAwait); safeErr != nil {
			return "", errors.Join(err, safeErr)
		}
		return "", abortedResult(ctx, stopClosed(stop), err)
	}

	stopBeforeAck, err := waitForRecording(ctx, stop, deps)
	if err != nil {
		if safeErr := abort(abortStartupAndAwait); safeErr != nil {
			return "", errors.Join(abortedResult(ctx, false, err), safeErr)
		}
		return "", abortedResult(ctx, stopBeforeAck, err)
	}
	if stopBeforeAck || stopClosed(stop) {
		return "", abort(abortAndAwait)
	}
	if ready != nil {
		ready()
	}

	select {
	case <-stop:
	case <-ctx.Done():
		if safeErr := abort(abortAndAwait); safeErr != nil {
			return "", errors.Join(ctx.Err(), safeErr)
		}
		return "", ctx.Err()
	}

	if _, stopErr := deps.command(ctx, "record", "stop"); stopErr != nil {
		// A stop signal may have reached the daemon before its CLI process
		// reported an error. Cancel and wait before removing our path.
		if safeErr := abort(abortAndAwait); safeErr != nil {
			return "", errors.Join(stopErr, safeErr)
		}
		return "", abortedResult(ctx, false, fmt.Errorf("stop Voxtype recording: %w", stopErr))
	}

	state, err = waitForIdle(ctx, deps, deps.transcriptionTimeout(options))
	if err != nil {
		err = fmt.Errorf("wait for Voxtype transcription: %w", err)
		if safeErr := abort(abortAndAwait); safeErr != nil {
			return "", errors.Join(err, safeErr)
		}
		return "", abortedResult(ctx, false, err)
	}
	if state == stateStopped {
		return "", errors.New("Voxtype daemon stopped while transcribing; restart the daemon and try again")
	}
	return readTranscript(transcriptPath)
}

// abortedResult ranks the outcomes of a recording that ended early and left
// Voxtype idle: cancellation first, then a released key (no transcript and no
// error), then the failure that caused the abort.
func abortedResult(ctx context.Context, released bool, failure error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if released {
		return nil
	}
	return failure
}

func startRecording(ctx context.Context, stop <-chan struct{}, transcriptPath string, options RecordOptions, deps recordDeps) error {
	args := []string{"record", "start", "--file=" + transcriptPath}
	if model := strings.TrimSpace(options.Model); model != "" {
		args = append(args, "--model="+model)
	}
	// A release while the start signal is still in flight must interrupt the
	// client process, but we still inspect daemon state before deciding that
	// cleanup is safe.
	startCtx, cancel := contextWithStop(ctx, stop)
	defer cancel()
	_, err := deps.command(startCtx, args...)
	return err
}

func readTranscript(path string) (string, error) {
	contents, err := os.ReadFile(path)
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
	state daemonState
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

func daemonStateError(state daemonState) error {
	switch state {
	case stateStopped:
		return errors.New("Voxtype daemon is stopped; start it before dictating")
	case stateRecording, stateTranscribing, stateStreaming:
		return daemonBusyError{state: state}
	default:
		return fmt.Errorf("Voxtype reported unsupported daemon state %q", state)
	}
}

func status(ctx context.Context, deps recordDeps) (daemonState, error) {
	output, err := deps.command(ctx, "status", "--format", "json")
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
	return daemonState(state), nil
}

// waitForRecording polls until Voxtype acknowledges the start. It also reports
// whether stop was closed in the meantime, which the caller needs even on error.
func waitForRecording(ctx context.Context, stop <-chan struct{}, deps recordDeps) (bool, error) {
	deadline := deps.now().Add(deps.startAckTimeout)
	stopRequested := stopClosed(stop)
	var poll *time.Timer
	defer func() {
		if poll != nil {
			poll.Stop()
		}
	}()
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
		case stateRecording:
			return stopRequested, nil
		case stateIdle:
			// The start signal is asynchronous; keep waiting for its ack.
		case stateStopped:
			return stopRequested, errors.New("Voxtype daemon stopped before recording started; start the daemon and try again")
		default:
			return stopRequested, daemonStateError(state)
		}

		stopRequested = stopRequested || stopClosed(stop)
		timer, ok := deps.pollTimer(deadline, &poll)
		if !ok {
			return stopRequested, errors.New("timed out waiting for Voxtype to acknowledge recording; check the daemon and audio setup")
		}
		// A release that was already seen must not cut every later poll short.
		release := stop
		if stopRequested {
			release = nil
		}
		select {
		case <-ctx.Done():
			return stopRequested, ctx.Err()
		case <-release:
			stopRequested = true
		case <-timer:
		}
	}
}

// waitForIdle polls until Voxtype is idle or stopped and returns that state.
func waitForIdle(ctx context.Context, deps recordDeps, timeout time.Duration) (daemonState, error) {
	deadline := deps.now().Add(timeout)
	var poll *time.Timer
	defer func() {
		if poll != nil {
			poll.Stop()
		}
	}()
	for {
		state, err := status(ctx, deps)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", err
		}
		if state == stateIdle || state == stateStopped {
			return state, nil
		}
		timer, ok := deps.pollTimer(deadline, &poll)
		if !ok {
			return "", context.DeadlineExceeded
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer:
		}
	}
}

// cancelIfBusy cancels the recording only when the daemon is in one of the
// given states: a cancel must never reach an idle daemon, for example after a
// start command that failed before reaching it. The caller has already
// established that this operation owns whatever recording is observed.
func cancelIfBusy(deps recordDeps, busy ...daemonState) error {
	ctx, cancel := context.WithTimeout(context.Background(), deps.commandTimeout)
	defer cancel()
	state, err := status(ctx, deps)
	if err != nil {
		return err
	}
	if !slices.Contains(busy, state) {
		return nil
	}
	_, err = deps.command(context.Background(), "record", "cancel")
	return err
}

func waitForSafeStop(deps recordDeps) error {
	_, err := waitForIdle(context.Background(), deps, deps.cancelAckTimeout)
	return err
}

// abortAndAwait always waits for the daemon to settle, even when the cancel
// itself could not be sent.
func abortAndAwait(deps recordDeps) error {
	cancelErr := cancelIfBusy(deps, stateRecording, stateTranscribing, stateStreaming)
	return errors.Join(cancelErr, waitForSafeStop(deps))
}

// abortStartupAndAwait covers the window before recording was acknowledged,
// when only an actual recording can belong to this operation.
func abortStartupAndAwait(deps recordDeps) error {
	if err := cancelIfBusy(deps, stateRecording); err != nil {
		return err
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
