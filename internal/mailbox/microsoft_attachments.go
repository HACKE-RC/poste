package mailbox

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Graph requires sequential ranges smaller than 4 MiB. Two MiB also matches
// the Outlook upload-session documentation (not OneDrive's chunk requirements).
const graphUploadChunkSize = 2 << 20

type graphFileAttachment struct {
	Type         string `json:"@odata.type"`
	Name         string `json:"name"`
	ContentType  string `json:"contentType"`
	ContentID    string `json:"contentId,omitempty"`
	ContentBytes []byte `json:"contentBytes"`
}

func graphAttachmentPayload(a Attachment, includeData bool) graphFileAttachment {
	payload := graphFileAttachment{Type: "#microsoft.graph.fileAttachment", Name: a.Name, ContentType: attachmentMediaType(a), ContentID: a.ContentID, ContentBytes: []byte{}}
	if includeData {
		payload.ContentBytes = a.Data
		if payload.ContentBytes == nil {
			payload.ContentBytes = []byte{}
		}
	}
	return payload
}

func graphAttachmentJSONSize(a Attachment) int64 {
	metadata, _ := json.Marshal(graphAttachmentPayload(a, false))
	return int64(len(metadata)) + graphBase64Size(int64(len(a.Data)))
}

type graphAttachmentUploadSession struct {
	UploadURL          string    `json:"uploadUrl"`
	ExpirationDateTime time.Time `json:"expirationDateTime"`
	NextExpectedRanges []string  `json:"nextExpectedRanges"`
}

// uploadDraftAttachments only adds attachments to the caller's known draft.
// The caller controls deletion on failure; never delete a pre-existing draft
// merely because an upload was interrupted.
func (g *Microsoft) uploadDraftAttachments(messageID string, attachments []Attachment) error {
	if messageID == "" {
		return errors.New("Outlook attachment upload requires a known draft")
	}
	if err := validateAttachments(attachments, g.AttachmentLimits()); err != nil {
		return err
	}
	path := "/me/messages/" + url.PathEscape(messageID) + "/attachments"
	for _, a := range attachments {
		if len(a.Data) < graphSmallAttachmentLimit {
			if graphAttachmentJSONSize(a) > graphRequestLimit {
				return errors.New("Outlook attachment exceeds the 4 MiB encoded upload limit; shorten the filename or reduce the file slightly")
			}
			if err := g.json("POST", path, graphAttachmentPayload(a, true), nil); err != nil {
				return graphAttachmentFailure("attach the file", err)
			}
			continue
		}
		var session graphAttachmentUploadSession
		item := map[string]any{"attachmentType": "file", "name": a.Name, "size": len(a.Data), "contentType": attachmentMediaType(a)}
		if a.ContentID != "" {
			item["contentId"] = a.ContentID
		}
		if err := g.json("POST", path+"/createUploadSession", map[string]any{"AttachmentItem": item}, &session); err != nil {
			return graphAttachmentFailure("start the attachment upload", err)
		}
		if err := g.uploadAttachment(session, a.Data); err != nil {
			return err
		}
	}
	return nil
}

func graphAttachmentFailure(action string, err error) error {
	// A transport error can contain the preauthenticated upload URL. Neither
	// that URL nor provider response bodies may escape into statuses or logs.
	if errors.Is(err, ErrAuthentication) {
		return fmt.Errorf("%w: sign in to Microsoft again", ErrAuthentication)
	}
	var api *graphAPIError
	if errors.As(err, &api) {
		return fmt.Errorf("Outlook could not %s (HTTP %d); check mailbox limits and mail permissions", action, api.status)
	}
	return fmt.Errorf("Outlook could not %s; check the connection and mail permissions", action)
}

func safeGraphUploadURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() == "outlook.office.com" && (u.Port() == "" || u.Port() == "443") && u.User == nil && u.Fragment == "" && strings.HasPrefix(u.Path, "/api/") && !hasPathTraversal(u.RawPath, u.Path)
}

func (g *Microsoft) attachmentUploadClient() *http.Client {
	client := *g.client
	// Upload URLs carry their own short-lived credential; do not send the Graph
	// bearer token, even though Graph and Outlook are both Microsoft services.
	for {
		transport, ok := client.Transport.(*oauth2.Transport)
		if !ok {
			break
		}
		client.Transport = transport.Base
	}
	client.Jar = nil
	client.Timeout = 90 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

func expectedGraphUploadOffset(ranges []string, expected int) bool {
	if len(ranges) != 1 {
		return false
	}
	parts := strings.SplitN(ranges[0], "-", 2)
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start != int64(expected) {
		return false
	}
	if len(parts) == 2 && parts[1] != "" {
		end, err := strconv.ParseInt(parts[1], 10, 64)
		return err == nil && end >= start
	}
	return true
}

func (g *Microsoft) uploadAttachment(session graphAttachmentUploadSession, data []byte) error {
	if !safeGraphUploadURL(session.UploadURL) {
		return errors.New("Outlook returned an unsafe attachment upload endpoint")
	}
	if !expectedGraphUploadOffset(session.NextExpectedRanges, 0) {
		return errors.New("Outlook returned an invalid attachment upload range")
	}
	deadline := time.Now().Add(15 * time.Minute)
	if !session.ExpirationDateTime.IsZero() && session.ExpirationDateTime.Before(deadline) {
		deadline = session.ExpirationDateTime
	}
	if !deadline.After(time.Now()) {
		return errors.New("Outlook attachment upload session expired; try again")
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	client := g.attachmentUploadClient()
	for offset := 0; offset < len(data); {
		end := min(offset+graphUploadChunkSize, len(data))
		req, err := http.NewRequestWithContext(ctx, "PUT", session.UploadURL, bytes.NewReader(data[offset:end]))
		if err != nil {
			return errors.New("Outlook attachment upload request could not be created")
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, end-1, len(data)))
		response, err := client.Do(req)
		if err != nil {
			return errors.New("Outlook attachment upload was interrupted; message was not sent")
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
		response.Body.Close()
		if readErr != nil || len(body) > 64<<10 {
			return errors.New("Outlook attachment upload returned an unreadable response; message was not sent")
		}
		if response.StatusCode == http.StatusCreated && end == len(data) {
			return nil
		}
		if response.StatusCode != http.StatusOK || end == len(data) {
			return fmt.Errorf("Outlook did not confirm attachment completion (HTTP %d); message was not sent", response.StatusCode)
		}
		var progress graphAttachmentUploadSession
		if json.Unmarshal(body, &progress) != nil || !expectedGraphUploadOffset(progress.NextExpectedRanges, end) {
			return errors.New("Outlook attachment upload returned an unexpected range; message was not sent")
		}
		offset = end
	}
	return errors.New("Outlook did not confirm attachment completion; message was not sent")
}

// graphDraftMIME writes base64 directly around the MIME encoder, avoiding a
// second full MIME allocation. Bcc is submission metadata only for Graph.
func graphDraftMIME(from string, d Draft) ([]byte, error) {
	size, err := mimeDraftSize(from, d, true)
	if err != nil {
		return nil, err
	}
	if graphBase64Size(size) > graphRequestLimit {
		return nil, errors.New("Outlook MIME submission exceeds the 4 MiB Graph request limit")
	}
	var b bytes.Buffer
	b.Grow(int(graphBase64Size(size)))
	encoder := base64.NewEncoder(base64.StdEncoding, &b)
	if _, err = encodeDraftMIME(encoder, from, d, true); err != nil {
		return nil, err
	}
	if err = encoder.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
