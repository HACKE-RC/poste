package otp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A subprocess exercises the real pipe protocol without installing a model.
func TestWorkerProcess(t *testing.T) {
	if os.Getenv("POSTE_OTP_TEST_WORKER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct{ Text string }
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(3)
		}
		switch req.Text {
		case "crash":
			os.Exit(4)
		case "hang":
			time.Sleep(time.Minute)
		case "slow":
			time.Sleep(150 * time.Millisecond)
		case "malformed":
			fmt.Println("not json")
			continue
		case "model error":
			fmt.Println(`{"error":"private model details"}`)
			continue
		}
		matches := []Match{}
		if req.Text != "" {
			matches = append(matches, Match{Text: req.Text, Start: 0, End: len([]rune(req.Text)), Confidence: 0.99})
		}
		_ = json.NewEncoder(os.Stdout).Encode(response{Matches: matches})
	}
	os.Exit(0)
}
func testClient(t *testing.T) (*Client, *int) {
	t.Helper()
	count := new(int)
	c := NewClient()
	c.start = func() (*exec.Cmd, error) {
		*count++
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerProcess$")
		cmd.Env = append(os.Environ(), "POSTE_OTP_TEST_WORKER=1")
		return cmd, nil
	}
	t.Cleanup(c.Close)
	return c, count
}
func TestWorkerReuseAndRetry(t *testing.T) {
	c, count := testClient(t)
	for _, text := range []string{"004219", "é🔑004219"} {
		matches, err := c.Extract(context.Background(), text)
		if err != nil || len(matches) != 1 || matches[0].Text != text {
			t.Fatalf("matches=%v err=%v", matches, err)
		}
	}
	if *count != 1 {
		t.Fatal("worker was not reused")
	}
	for _, bad := range []string{"crash", "malformed", "model error"} {
		if _, err := c.Extract(context.Background(), bad); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unsafe error: %v", err)
		}
		if _, err := c.Extract(context.Background(), "004219"); err != nil {
			t.Fatal(err)
		}
	}
}
func TestWorkerCancellationAndClose(t *testing.T) {
	c, _ := testClient(t)
	c.drainTimeout = 100 * time.Millisecond
	if _, err := c.Extract(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Extract(ctx, "hang"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := c.Extract(context.Background(), "004219"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.Extract(context.Background(), "hang"); done <- err }()
	c.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed request succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close did not stop request")
	}
	if _, err := c.Extract(context.Background(), "004219"); err == nil {
		t.Fatal("closed client restarted")
	}
}

func TestCanceledInferenceKeepsWarmWorkerAndDiscardsOldReply(t *testing.T) {
	c, count := testClient(t)
	if _, err := c.Extract(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.Extract(ctx, "slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	matches, err := c.Extract(context.Background(), "004219")
	if err != nil || len(matches) != 1 || matches[0].Text != "004219" {
		t.Fatalf("stale reply: %v %v", matches, err)
	}
	if *count != 1 {
		t.Fatal("navigation forced a model reload")
	}
}
func TestSourceSpanValidation(t *testing.T) {
	text := []rune("é🔑 004219")
	good := Match{Text: "004219", Start: 3, End: 9, Confidence: .9}
	if err := validate(text, []Match{good}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Match{
		{Text: "004219", Start: 4, End: 10, Confidence: .9},
		{Text: "883104", Start: 3, End: 9, Confidence: .9},
		{Text: "", Start: 3, End: 3, Confidence: .9},
		{Text: "004219", Start: 3, End: 9, Confidence: 1.1},
	} {
		if validate(text, []Match{bad}) == nil {
			t.Fatalf("accepted invalid span: %+v", bad)
		}
	}
}
