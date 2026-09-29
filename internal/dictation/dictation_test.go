package dictation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRecordUsesFileOutputAndModel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Voxtype CLI contract is Unix-oriented")
	}

	dir := t.TempDir()
	binary := filepath.Join(dir, "voxtype")
	const script = `#!/bin/sh
set -eu
state="$VOXTYPE_TEST_STATE"
log="$VOXTYPE_TEST_LOG"
transcript="$VOXTYPE_TEST_TRANSCRIPT"
if [ "$1" = status ]; then
    current=$(cat "$state")
    printf '{"alt":"%s","class":"%s"}\n' "$current" "$current"
    exit 0
fi
if [ "$1" = record ] && [ "$2" = start ]; then
    for arg in "$@"; do
        case "$arg" in
            --file=*) printf '%s' "${arg#--file=}" > "$transcript" ;;
        esac
    done
    printf 'start %s\n' "$*" >> "$log"
    printf recording > "$state"
    exit 0
fi
if [ "$1" = record ] && [ "$2" = stop ]; then
    printf 'synthetic transcript' > "$(cat "$transcript")"
    printf idle > "$state"
    printf 'stop\n' >> "$log"
    exit 0
fi
printf 'unexpected command: %s\n' "$*" >&2
exit 1
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	log := filepath.Join(dir, "log")
	transcript := filepath.Join(dir, "transcript-path")
	if err := os.WriteFile(state, []byte("idle"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("VOXTYPE_TEST_STATE", state)
	t.Setenv("VOXTYPE_TEST_LOG", log)
	t.Setenv("VOXTYPE_TEST_TRANSCRIPT", transcript)

	stop := make(chan struct{})
	got, err := Record(context.Background(), stop, func() { close(stop) }, RecordOptions{
		Model:                "small.en",
		TranscriptionTimeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "synthetic transcript" {
		t.Fatalf("transcript=%q", got)
	}
	logContents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logContents), "--model=small.en") {
		t.Fatalf("start command omitted model: %q", logContents)
	}
	pathBytes, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(string(pathBytes)); !os.IsNotExist(err) {
		t.Fatalf("temporary transcript path still exists: %q (%v)", pathBytes, err)
	}
}

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) current() time.Time {
	return c.now
}

func (c *fakeClock) advanceAfter(duration time.Duration) <-chan time.Time {
	c.now = c.now.Add(duration)
	timer := make(chan time.Time)
	close(timer)
	return timer
}

type fakeVoxtype struct {
	state       string
	startState  string
	stopState   string
	cancelState string
	stopErr     error
	statuses    int
	statusHook  func(*fakeVoxtype)
}

func (f *fakeVoxtype) run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(args) > 0 && args[0] == "status" {
		f.statuses++
		if f.statusHook != nil {
			f.statusHook(f)
		}
		return []byte(`{"alt":"` + f.state + `"}`), nil
	}
	if len(args) >= 2 && args[0] == "record" {
		switch args[1] {
		case "start":
			f.state = f.startState
			return nil, nil
		case "stop":
			f.state = f.stopState
			return nil, f.stopErr
		case "cancel":
			f.state = f.cancelState
			return nil, nil
		}
	}
	return nil, errors.New("unexpected fake Voxtype command")
}

func newFakeDeps(t *testing.T, fake *fakeVoxtype, clock *fakeClock) (recordDeps, *string) {
	t.Helper()
	dir := t.TempDir()
	transcriptPath := filepath.Join(dir, "transcript.txt")
	if err := os.WriteFile(transcriptPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deps := recordDeps{
		binary:            "fake-voxtype",
		run:               fake.run,
		newTranscriptPath: func() (string, string, error) { return dir, transcriptPath, nil },
		now:               clock.current,
		after:             clock.advanceAfter,
		commandTimeout:    time.Millisecond,
		startAckTimeout:   3 * time.Millisecond,
		cancelAckTimeout:  3 * time.Millisecond,
		pollInterval:      time.Millisecond,
		transcriptionTimeout: func(RecordOptions) time.Duration {
			return 3 * time.Millisecond
		},
	}
	return deps, &transcriptPath
}

func TestRecordStartupAckTimeoutCleansPrivateTranscript(t *testing.T) {
	fake := &fakeVoxtype{state: "idle", startState: "idle", stopState: "idle", cancelState: "idle"}
	clock := &fakeClock{now: time.Unix(0, 0)}
	deps, transcriptPath := newFakeDeps(t, fake, clock)
	readyCalls := 0

	_, err := recordWithDeps(context.Background(), make(chan struct{}), func() { readyCalls++ }, RecordOptions{}, deps)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting") {
		t.Fatalf("error=%v, want startup acknowledgement timeout", err)
	}
	if readyCalls != 0 {
		t.Fatalf("ready calls=%d, want none", readyCalls)
	}
	if _, err := os.Stat(*transcriptPath); !os.IsNotExist(err) {
		t.Fatalf("private transcript retained after acknowledged cleanup: %v", err)
	}
}

func TestRecordReleaseBeforeAckDoesNotPublishReady(t *testing.T) {
	fake := &fakeVoxtype{state: "idle", startState: "recording", stopState: "idle", cancelState: "idle"}
	clock := &fakeClock{now: time.Unix(0, 0)}
	deps, transcriptPath := newFakeDeps(t, fake, clock)
	stop := make(chan struct{})
	close(stop)
	readyCalls := 0

	got, err := recordWithDeps(context.Background(), stop, func() { readyCalls++ }, RecordOptions{}, deps)
	if err != nil {
		t.Fatalf("record error=%v", err)
	}
	if got != "" || readyCalls != 0 {
		t.Fatalf("got=%q ready calls=%d, want empty transcript and no ready", got, readyCalls)
	}
	if _, err := os.Stat(*transcriptPath); !os.IsNotExist(err) {
		t.Fatalf("private transcript retained: %v", err)
	}
}

func TestRecordCancellationDuringStartupCleansAfterSafeStop(t *testing.T) {
	fake := &fakeVoxtype{state: "idle", startState: "idle", stopState: "idle", cancelState: "idle"}
	ctx, cancel := context.WithCancel(context.Background())
	fake.statusHook = func(f *fakeVoxtype) {
		if f.statuses == 2 {
			cancel()
		}
	}
	clock := &fakeClock{now: time.Unix(0, 0)}
	deps, transcriptPath := newFakeDeps(t, fake, clock)

	_, err := recordWithDeps(ctx, make(chan struct{}), nil, RecordOptions{}, deps)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v, want context cancellation", err)
	}
	if _, err := os.Stat(*transcriptPath); !os.IsNotExist(err) {
		t.Fatalf("private transcript retained after safe startup cancellation: %v", err)
	}
}

func TestRecordCancellationDuringTranscriptionCleansAfterSafeStop(t *testing.T) {
	fake := &fakeVoxtype{state: "idle", startState: "recording", stopState: "transcribing", cancelState: "idle"}
	ctx, cancel := context.WithCancel(context.Background())
	clock := &fakeClock{now: time.Unix(0, 0)}
	deps, transcriptPath := newFakeDeps(t, fake, clock)

	_, err := recordWithDeps(ctx, make(chan struct{}), func() { cancel() }, RecordOptions{}, deps)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v, want context cancellation", err)
	}
	if _, err := os.Stat(*transcriptPath); !os.IsNotExist(err) {
		t.Fatalf("private transcript retained after safe transcription cancellation: %v", err)
	}
}

func TestRecordStopFailureCancelsAndCleansAfterSafeStop(t *testing.T) {
	fake := &fakeVoxtype{
		state:       "idle",
		startState:  "recording",
		stopState:   "transcribing",
		cancelState: "idle",
		stopErr:     errors.New("stop command failed"),
	}
	clock := &fakeClock{now: time.Unix(0, 0)}
	deps, transcriptPath := newFakeDeps(t, fake, clock)
	stop := make(chan struct{})

	_, err := recordWithDeps(context.Background(), stop, func() { close(stop) }, RecordOptions{}, deps)
	if err == nil || !strings.Contains(err.Error(), "stop Voxtype recording") {
		t.Fatalf("error=%v, want stop failure", err)
	}
	if _, err := os.Stat(*transcriptPath); !os.IsNotExist(err) {
		t.Fatalf("private transcript retained after acknowledged cancellation: %v", err)
	}
}

func TestRecordTranscriptionTimeoutRetainsWhenCancellationIsNotAcknowledged(t *testing.T) {
	fake := &fakeVoxtype{state: "idle", startState: "recording", stopState: "transcribing", cancelState: "transcribing"}
	clock := &fakeClock{now: time.Unix(0, 0)}
	deps, transcriptPath := newFakeDeps(t, fake, clock)
	stop := make(chan struct{})

	_, err := recordWithDeps(context.Background(), stop, func() { close(stop) }, RecordOptions{}, deps)
	if err == nil || !strings.Contains(err.Error(), "wait for Voxtype transcription") {
		t.Fatalf("error=%v, want transcription timeout", err)
	}
	if _, err := os.Stat(*transcriptPath); err != nil {
		t.Fatalf("private transcript removed while cancellation was unacknowledged: %v", err)
	}
}

func TestRecordBusyAndStoppedStates(t *testing.T) {
	for _, test := range []struct {
		state string
		want  string
	}{
		{state: "recording", want: "busy (recording)"},
		{state: "stopped", want: "stopped; start"},
	} {
		t.Run(test.state, func(t *testing.T) {
			fake := &fakeVoxtype{state: test.state}
			clock := &fakeClock{now: time.Unix(0, 0)}
			deps, _ := newFakeDeps(t, fake, clock)
			_, err := recordWithDeps(context.Background(), make(chan struct{}), nil, RecordOptions{}, deps)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error=%v, want %q", err, test.want)
			}
			if fake.statuses != 1 {
				t.Fatalf("status calls=%d, want one preflight status", fake.statuses)
			}
		})
	}
}
