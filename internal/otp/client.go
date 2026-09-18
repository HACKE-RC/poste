// Package otp runs GLiNER2.5 Small locally through its official Python framework.
package otp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const MaxCharacters = 65536

//go:embed runtime/worker.py runtime/pyproject.toml runtime/uv.lock
var runtimeFiles embed.FS

type Match struct {
	Text       string  `json:"text"`
	Start      int     `json:"start"` // Unicode character offsets, not UTF-8 bytes.
	End        int     `json:"end"`
	Confidence float64 `json:"confidence"`
}

type Extractor interface {
	Extract(context.Context, string) ([]Match, error)
}

type response struct {
	Matches []Match `json:"matches"`
	Error   string  `json:"error"`
}

type workerResult struct {
	response response
	err      error
}

// Client serializes requests to a single warm worker. Text is sent only through
// anonymous pipes; it is never placed in process arguments or written to disk.
type Client struct {
	gate         chan struct{}
	closed       chan struct{}
	once         sync.Once
	cmd          *exec.Cmd
	input        io.WriteCloser
	output       *bufio.Reader
	start        func() (*exec.Cmd, error)
	drainTimeout time.Duration
}

var Default = NewClient()

func NewClient() *Client {
	return &Client{gate: make(chan struct{}, 1), closed: make(chan struct{}), start: workerCommand, drainTimeout: 30 * time.Second}
}

func (c *Client) Extract(ctx context.Context, text string) ([]Match, error) {
	chars := []rune(text)
	if len(chars) > MaxCharacters {
		return nil, errors.New("email exceeds the local OTP model input limit")
	}
	release := true
	select {
	case c.gate <- struct{}{}:
		defer func() {
			if release {
				<-c.gate
			}
		}()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closed:
		return nil, errors.New("local OTP worker is closed")
	}
	select {
	case <-c.closed:
		return nil, errors.New("local OTP worker is closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	if c.cmd == nil {
		if err := c.launch(); err != nil {
			return nil, err
		}
	}
	done := make(chan workerResult, 1)
	input, output := c.input, c.output
	go func() {
		err := json.NewEncoder(input).Encode(struct {
			Text string `json:"text"`
		}{text})
		var reply response
		if err == nil {
			// Bounded replies prevent a broken worker from exhausting the TUI.
			var line []byte
			line, err = output.ReadSlice('\n')
			if err == nil {
				err = json.Unmarshal(line, &reply)
			}
		}
		done <- workerResult{reply, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			c.stop()
			return nil, errors.New("local OTP worker stopped; press Shift+Y to retry")
		}
		if r.response.Error != "" {
			c.stop()
			return nil, errors.New("local OTP model could not process this message; press Shift+Y to retry")
		}
		if err := validate(chars, r.response.Matches); err != nil {
			return nil, err
		}
		return r.response.Matches, nil
	case <-ctx.Done():
		// Navigation cancels the UI request, not the loaded model. Keep the
		// gate until its response is drained so it cannot become the next reply.
		release = false
		go c.drainCanceled(done)
		return nil, ctx.Err()
	case <-c.closed:
		c.stop()
		<-done
		return nil, errors.New("local OTP worker is closed")
	}
}

func (c *Client) drainCanceled(done <-chan workerResult) {
	defer func() { <-c.gate }()
	timer := time.NewTimer(c.drainTimeout)
	defer timer.Stop()
	select {
	case r := <-done:
		if r.err != nil || r.response.Error != "" {
			c.stop()
		}
	case <-timer.C:
		c.stop()
		<-done
	case <-c.closed:
		c.stop()
		<-done
	}
}

func validate(text []rune, matches []Match) error {
	for _, m := range matches {
		if m.Start < 0 || m.End <= m.Start || m.End > len(text) ||
			m.Confidence < 0 || m.Confidence > 1 || math.IsNaN(m.Confidence) ||
			string(text[m.Start:m.End]) != m.Text {
			return errors.New("local OTP model returned an invalid source span; nothing was copied")
		}
	}
	return nil
}

func (c *Client) launch() error {
	cmd, err := c.start()
	if err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = io.Discard
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return fmt.Errorf("start local OTP worker: %w", err)
	}
	c.cmd, c.input, c.output = cmd, input, bufio.NewReaderSize(output, 1<<20)
	return nil
}

func (c *Client) stop() {
	if c.cmd == nil {
		return
	}
	_ = c.input.Close()
	// uv may be the parent of Python: terminate both, including on app exit.
	_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
	_ = c.cmd.Wait()
	c.cmd, c.input, c.output = nil, nil, nil
}

func (c *Client) Close() {
	c.once.Do(func() { close(c.closed) })
	c.gate <- struct{}{}
	c.stop()
	<-c.gate
}

func runtimeDirectory() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	for _, name := range []string{"worker.py", "pyproject.toml", "uv.lock"} {
		data, _ := runtimeFiles.ReadFile("runtime/" + name)
		hash.Write(data)
	}
	return filepath.Join(cache, "poste", "otp", fmt.Sprintf("%x", hash.Sum(nil)[:8])), nil
}

// Installed allows startup to warm an already prepared runtime without forcing
// a first-run model installation just to open an inbox.
func Installed() bool {
	dir, err := runtimeDirectory()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, ".venv", "bin", "python"))
	return err == nil
}

func workerCommand() (*exec.Cmd, error) {
	dir, err := runtimeDirectory()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	for _, name := range []string{"worker.py", "pyproject.toml", "uv.lock"} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		data, _ := runtimeFiles.ReadFile("runtime/" + name)
		file, err := os.CreateTemp(dir, ".runtime-")
		if err != nil {
			return nil, err
		}
		_, err = file.Write(data)
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(file.Name(), path)
		}
		if err != nil {
			_ = os.Remove(file.Name())
			return nil, err
		}
	}
	uv, err := exec.LookPath("uv")
	if err != nil {
		return nil, errors.New("local OTP setup requires uv; install uv to enable GLiNER2.5 Small")
	}
	cmd := exec.Command(uv, "run", "--frozen", "--project", dir, "--python", "3.12", "python", "-u", filepath.Join(dir, "worker.py"))
	cmd.Env = append(os.Environ(), "UV_NO_PROGRESS=1", "UV_PROJECT_ENVIRONMENT="+filepath.Join(dir, ".venv"), "HF_HUB_DISABLE_TELEMETRY=1")
	return cmd, nil
}
