// otp-normalize applies Poste's production OTP normalization to JSONL fixtures.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"poste/internal/ui"
)

type request struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
	HTML    string `json:"html"`
}

func run(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		var in request
		if err := json.Unmarshal(scanner.Bytes(), &in); err != nil {
			return fmt.Errorf("invalid normalization fixture: %w", err)
		}
		out := struct {
			Text string `json:"text"`
		}{ui.NormalizeOTPText(in.Subject, in.Body, in.HTML)}
		if err := encoder.Encode(out); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
