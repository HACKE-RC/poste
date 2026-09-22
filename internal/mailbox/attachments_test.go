package mailbox

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type attachmentRoundTripper func(*http.Request) (*http.Response, error)

func (f attachmentRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func attachmentResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestMicrosoftSmallAttachmentMIMEPreservesRecipients(t *testing.T) {
	var sends int
	d := Draft{To: "to@example.com", CC: "copy@example.com", BCC: "hidden@example.com", ReplyTo: "reply@example.com", InReplyTo: "parent@example.com", Subject: "Résumé", Body: "Hello", Attachments: []Attachment{{Name: "notes.txt", Data: []byte("attachment bytes")}}}
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sends++
		if r.Method != "POST" || r.URL.Path != "/v1.0/me/sendMail" || r.Header.Get("Content-Type") != "text/plain" {
			t.Errorf("unexpected MIME send: %s %s", r.Method, r.URL.Path)
		}
		raw, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, r.Body))
		if err != nil {
			t.Error(err)
			return
		}
		message, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Error(err)
			return
		}
		for name, address := range map[string]string{"To": d.To, "Cc": d.CC, "Bcc": d.BCC, "Reply-To": d.ReplyTo} {
			parsed, err := message.Header.AddressList(name)
			if err != nil || len(parsed) != 1 || parsed[0].Address != address {
				t.Errorf("%s recipient lost", name)
			}
		}
		if message.Header.Get("In-Reply-To") != "<parent@example.com>" {
			t.Error("reply threading lost")
		}
		_, parameters, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
		if err != nil {
			t.Error(err)
			return
		}
		reader := multipart.NewReader(message.Body, parameters["boundary"])
		if _, err = reader.NextPart(); err != nil {
			t.Error(err)
			return
		}
		part, err := reader.NextPart()
		if err != nil {
			t.Error(err)
			return
		}
		content, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil || part.FileName() != d.Attachments[0].Name || !bytes.Equal(content, d.Attachments[0].Data) {
			t.Error("MIME attachment changed")
		}
		w.WriteHeader(http.StatusAccepted)
	})
	if err := g.Send(d); err != nil || sends != 1 {
		t.Fatalf("small MIME send failed: %v, sends %d", err, sends)
	}
}

func TestMicrosoftLargeAttachmentUploadsInOrderAndSendsOnce(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprintf("uncertain=%t", uncertain), func(t *testing.T) {
			large := bytes.Repeat([]byte("ab\x00z"), (5<<20)/4)
			d := Draft{To: "to@example.com", CC: "copy@example.com", BCC: "hidden@example.com", ReplyTo: "reply@example.com", InReplyTo: "parent@example.com", Body: "Hello", Attachments: []Attachment{{Name: "large.bin", Data: large}, {Name: "small.txt", Data: []byte("small")}}}
			var sends, deletes, chunks, attached, created int
			var uploaded []byte
			g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1.0/me/messages":
					created++
					raw, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, r.Body))
					if err != nil {
						t.Error(err)
						return
					}
					m, err := mail.ReadMessage(bytes.NewReader(raw))
					if err != nil {
						t.Error(err)
						return
					}
					for header, address := range map[string]string{"Cc": d.CC, "Bcc": d.BCC, "Reply-To": d.ReplyTo} {
						values, err := m.Header.AddressList(header)
						if err != nil || len(values) != 1 || values[0].Address != address {
							t.Errorf("draft lost %s", header)
						}
					}
					if m.Header.Get("In-Reply-To") != "<parent@example.com>" {
						t.Error("draft lost reply threading")
					}
					w.WriteHeader(http.StatusCreated)
					io.WriteString(w, `{"id":"created-draft"}`)
				case "POST /v1.0/me/messages/created-draft/attachments/createUploadSession":
					var payload struct {
						Item struct {
							Size              int
							Name, ContentType string
						} `json:"AttachmentItem"`
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Item.Size != len(large) || payload.Item.Name != "large.bin" {
						t.Error("bad session metadata")
					}
					json.NewEncoder(w).Encode(graphAttachmentUploadSession{UploadURL: "https://outlook.office.com/api/session?authtoken=private", ExpirationDateTime: time.Now().Add(time.Hour), NextExpectedRanges: []string{"0-"}})
				case "POST /v1.0/me/messages/created-draft/attachments":
					var attachment graphFileAttachment
					if err := json.NewDecoder(r.Body).Decode(&attachment); err != nil || attachment.Name != "small.txt" || string(attachment.ContentBytes) != "small" {
						t.Error("small attachment lost")
					}
					attached++
					w.WriteHeader(http.StatusCreated)
				case "POST /v1.0/me/messages/created-draft/send":
					sends++
					if !bytes.Equal(uploaded, large) || attached != 1 {
						t.Error("message sent before attachments completed")
					}
					if uncertain {
						w.WriteHeader(http.StatusServiceUnavailable)
					} else {
						w.WriteHeader(http.StatusAccepted)
					}
				case "DELETE /v1.0/me/mailFolders/drafts/messages/created-draft":
					deletes++
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			base := g.client.Transport
			g.client.Transport = &oauth2.Transport{Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "graph-only-secret"}), Base: attachmentRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "outlook.office.com" {
					return base.RoundTrip(r)
				}
				if r.Header.Get("Authorization") != "" {
					t.Error("Graph bearer token leaked to upload URL")
				}
				chunk, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				start := len(uploaded)
				end := start + len(chunk)
				if r.Method != "PUT" || r.ContentLength != int64(len(chunk)) || r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(large)) {
					t.Error("invalid upload range")
				}
				if len(chunk) > graphUploadChunkSize {
					t.Error("upload chunk too large")
				}
				uploaded = append(uploaded, chunk...)
				chunks++
				if end == len(large) {
					return attachmentResponse(http.StatusCreated, ""), nil
				}
				return attachmentResponse(http.StatusOK, fmt.Sprintf(`{"nextExpectedRanges":["%d-"]}`, end)), nil
			})}
			err := g.Send(d)
			if (err != nil) != uncertain || sends != 1 || deletes != 0 || created != 1 || chunks != 3 {
				t.Fatalf("unexpected send outcome: %v creates=%d sends=%d deletes=%d chunks=%d", err, created, sends, deletes, chunks)
			}
			if uncertain && !errors.Is(err, ErrDeliveryUncertain) {
				t.Fatal("outbox cannot classify uncertain delivery")
			}
		})
	}
}

func TestMicrosoftUploadFailuresDoNotSendAndCleanOnlyCreatedDraft(t *testing.T) {
	for _, failure := range []string{"host", "redirect", "transport", "range", "completion"} {
		t.Run(failure, func(t *testing.T) {
			var sends, deletes, uploads, redirects int
			g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1.0/me/messages":
					io.WriteString(w, `{"id":"ours"}`)
				case "POST /v1.0/me/messages/ours/attachments/createUploadSession":
					target := "https://outlook.office.com/api/session?authtoken=private"
					if failure == "host" {
						target = "https://outlook.office.com.attacker.example/api/session?authtoken=private"
					}
					json.NewEncoder(w).Encode(graphAttachmentUploadSession{UploadURL: target, NextExpectedRanges: []string{"0-"}})
				case "DELETE /v1.0/me/mailFolders/drafts/messages/ours":
					deletes++
					w.WriteHeader(http.StatusNoContent)
				case "POST /v1.0/me/messages/ours/send":
					sends++
					w.WriteHeader(http.StatusAccepted)
				default:
					t.Errorf("touched unowned resource: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			base := g.client.Transport
			g.client.Transport = attachmentRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "attacker.example" {
					redirects++
					return attachmentResponse(http.StatusCreated, ""), nil
				}
				if r.URL.Host != "outlook.office.com" {
					return base.RoundTrip(r)
				}
				uploads++
				switch failure {
				case "redirect":
					response := attachmentResponse(http.StatusTemporaryRedirect, "")
					response.Header.Set("Location", "https://attacker.example/stolen")
					return response, nil
				case "transport":
					return nil, errors.New("https://outlook.office.com/api/session?authtoken=private")
				case "range":
					return attachmentResponse(http.StatusOK, `{"nextExpectedRanges":["0-"]}`), nil
				case "completion":
					if uploads == 1 {
						return attachmentResponse(http.StatusOK, `{"nextExpectedRanges":["2097152"]}`), nil
					}
					return attachmentResponse(http.StatusOK, `{"nextExpectedRanges":["3145728"]}`), nil
				}
				return nil, errors.New("unexpected upload")
			})
			err := g.Send(Draft{To: "to@example.com", Body: "Hello", Attachments: []Attachment{{Name: "large.bin", Data: make([]byte, 3<<20)}}})
			if err == nil || sends != 0 || deletes != 1 || redirects != 0 || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "https://") {
				t.Fatalf("unsafe upload failure: %v sends=%d deletes=%d redirects=%d", err, sends, deletes, redirects)
			}
			if failure == "host" && uploads != 0 {
				t.Fatal("unsafe host was used")
			}
		})
	}
}

func TestProviderPreflightRejectsEncodedLimitsBeforeNetwork(t *testing.T) {
	var requests int
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) { requests++; w.WriteHeader(http.StatusAccepted) })
	// A body whose raw bytes fit easily can still exceed the Graph request
	// limit after quoted-printable and outer base64 encoding.
	d := Draft{To: "to@example.com", Body: strings.Repeat("=", 1100<<10)}
	service := NewCache(&Persistent{Service: g})
	if err := ValidateDraft(service, g.Email, d); err == nil {
		t.Fatal("encoded body was accepted")
	}
	if err := g.Send(d); err == nil || requests != 0 {
		t.Fatalf("invalid body reached provider: %v requests=%d", err, requests)
	}
	d.Body = "Hello"
	d.Attachments = []Attachment{{Name: "file.bin", Data: make([]byte, graphSmallAttachmentLimit-1)}}
	if err := ValidateDraft(service, g.Email, d); err == nil {
		t.Fatal("JSON base64 and metadata overhead ignored at single-upload boundary")
	}
	if err := g.Send(d); err == nil || requests != 0 {
		t.Fatal("oversized single-upload reached provider")
	}
	// Preserve Outlook limits through both cache wrappers while disconnected.
	d.Attachments[0].Data = make([]byte, 19<<20)
	outlook := NewCache(&Persistent{Service: Offline{Provider: "microsoft"}})
	if err := ValidateDraft(outlook, g.Email, d); err != nil {
		t.Fatalf("offline Outlook attachment rejected: %v", err)
	}
	if err := ValidateDraft(NewCache(Offline{}), g.Email, d); err == nil {
		t.Fatal("Gmail's safe raw attachment cap was lost")
	}
}

func TestProviderPreflightCountsMIMEPaddingAndQuotedPrintable(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 56, 57, 58, 4096} {
		d := Draft{To: "to@example.com", CC: "Copy <cc@example.com>", BCC: "Bcc <hidden@example.com>", ReplyTo: "reply@example.com", Subject: "Unicode résumé", Body: "Trailing space \n=\x00こんにちは", Attachments: []Attachment{{Name: "résumé.txt", Data: bytes.Repeat([]byte{0xff}, n)}}}
		encoded, err := graphDraftMIME("from@example.com", d)
		if err != nil {
			t.Fatal(err)
		}
		size, err := validateDraftSize("microsoft", "from@example.com", d)
		if err != nil || graphBase64Size(size) != int64(len(encoded)) {
			t.Fatalf("preflight disagrees with wire encoding for %d bytes: %d != %d (%v)", n, graphBase64Size(size), len(encoded), err)
		}
	}
}
