package mailbox

import (
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"strings"
)

const (
	gmailAttachmentLimit      = 18 << 20
	gmailMessageLimit         = 25 << 20
	outlookAttachmentLimit    = 25 << 20
	outlookMessageLimit       = 35 << 20
	graphRequestLimit         = 4 << 20
	graphSmallAttachmentLimit = 3 << 20
)

// ErrDeliveryUncertain means submission may have committed. Never automatically
// retry it: the sender must inspect Sent before choosing another submission.
var ErrDeliveryUncertain = errors.New("delivery uncertain")

// AttachmentLimits are conservative local sending limits, not a guarantee that
// the recipient's mailbox or an organization's policy will accept the message.
type AttachmentLimits struct {
	Provider              string
	FileBytes, TotalBytes int64
}

func AttachmentLimitsForProvider(provider string) AttachmentLimits {
	switch provider {
	case "microsoft":
		return AttachmentLimits{"Outlook", outlookAttachmentLimit, outlookAttachmentLimit}
	case "", "gmail":
		return AttachmentLimits{"Gmail", gmailAttachmentLimit, gmailAttachmentLimit}
	}
	// Other IMAP servers take at least 20 MB; Gmail's margin keeps clear of it.
	return AttachmentLimits{"Email", gmailAttachmentLimit, gmailAttachmentLimit}
}

func AttachmentLimitsFor(service Service) AttachmentLimits {
	if provider, ok := As[interface{ AttachmentLimits() AttachmentLimits }](service); ok {
		return provider.AttachmentLimits()
	}
	return AttachmentLimitsForProvider("")
}

// ValidateDraft performs the same local validation as sending, without creating
// provider drafts or accessing the network. Call before confirmation and queueing.
func ValidateDraft(service Service, from string, draft Draft) error {
	if provider, ok := As[interface{ ValidateDraft(string, Draft) error }](service); ok {
		return provider.ValidateDraft(from, draft)
	}
	return ValidateDraftForProvider("", from, draft)
}

// ValidateDraftForProvider keeps preflight provider-aware while using an offline
// cache whose Service no longer contains the account's live provider.
func ValidateDraftForProvider(provider, from string, draft Draft) error {
	_, err := validateDraftSize(provider, from, draft)
	return err
}

func (g *Microsoft) AttachmentLimits() AttachmentLimits {
	return AttachmentLimitsForProvider("microsoft")
}

func (g *Microsoft) ValidateDraft(from string, d Draft) error {
	return ValidateDraftForProvider("microsoft", from, d)
}

func (o Offline) AttachmentLimits() AttachmentLimits {
	return AttachmentLimitsForProvider(o.Provider)
}

func (o Offline) ValidateDraft(from string, d Draft) error {
	return ValidateDraftForProvider(o.Provider, from, d)
}

func validateAttachments(attachments []Attachment, limits AttachmentLimits) error {
	var total int64
	for _, a := range attachments {
		if strings.TrimSpace(a.Name) == "" || strings.ContainsAny(a.Name, "\r\n\x00") {
			return fmt.Errorf("attachment must have a valid filename")
		}
		if strings.ContainsAny(a.ContentID, "\r\n\x00") {
			return fmt.Errorf("invalid attachment content ID")
		}
		if _, _, err := mime.ParseMediaType(attachmentMediaType(a)); err != nil || strings.ContainsAny(a.ContentType, "\r\n\x00") {
			return fmt.Errorf("invalid attachment media type")
		}
		if int64(len(a.Data)) > limits.FileBytes {
			return fmt.Errorf("%s attachments must be at most %d MiB each; reduce the file or send a link", limits.Provider, limits.FileBytes>>20)
		}
		total += int64(len(a.Data))
		if total > limits.TotalBytes {
			return fmt.Errorf("%s attachments together must be at most %d MiB; remove files or send a link", limits.Provider, limits.TotalBytes>>20)
		}
	}
	return nil
}

func attachmentMediaType(a Attachment) string {
	if a.ContentType == "" {
		return "application/octet-stream"
	}
	return a.ContentType
}

func validateDraftSize(provider, from string, draft Draft) (int64, error) {
	if err := validateAttachments(draft.Attachments, AttachmentLimitsForProvider(provider)); err != nil {
		return 0, err
	}
	microsoft := provider == "microsoft"
	size, err := mimeDraftSize(from, draft, microsoft)
	if err != nil {
		return 0, err
	}
	limit := int64(gmailMessageLimit)
	if microsoft {
		limit = outlookMessageLimit
	}
	if size > limit {
		return 0, fmt.Errorf("%s message exceeds %d MiB after MIME encoding; shorten the body, reduce attachments, or send a link",
			AttachmentLimitsForProvider(provider).Provider, limit>>20)
	}
	if microsoft && graphBase64Size(size) > graphRequestLimit {
		if err = validateGraphUpload(from, draft); err != nil {
			return 0, err
		}
	}
	return size, nil
}

// A message too large for one Graph request is sent as a draft plus separate
// attachment uploads, so each of those requests must fit the limit on its own.
func validateGraphUpload(from string, draft Draft) error {
	withoutAttachments := draft
	withoutAttachments.Attachments = nil
	bodySize, err := mimeDraftSize(from, withoutAttachments, true)
	if err != nil {
		return err
	}
	if graphBase64Size(bodySize) > graphRequestLimit {
		return fmt.Errorf("Outlook message body and headers exceed the 4 MiB Graph request limit after MIME/base64 encoding; shorten the body or send it as an attachment")
	}
	for _, a := range draft.Attachments {
		if len(a.Data) < graphSmallAttachmentLimit && graphAttachmentJSONSize(a) > graphRequestLimit {
			return fmt.Errorf("Outlook attachment metadata and base64 exceed the 4 MiB single-upload limit; shorten the filename or reduce the file slightly")
		}
	}
	return nil
}

func graphBase64Size(n int64) int64 { return (n + 2) / 3 * 4 }

// Counting uses the same MIME writer as Encode. Attachment bytes need not be
// copied or base64-encoded merely to count their encoded lines and padding.
type mimeCounter struct{ n int64 }

func (c *mimeCounter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func mimeDraftSize(from string, d Draft, includeBCC bool) (int64, error) {
	var counter mimeCounter
	_, err := encodeDraftMIME(&counter, from, d, includeBCC)
	return counter.n, err
}

func mimeAttachmentSize(n int) int64 {
	encoded := int64(base64.StdEncoding.EncodedLen(n))
	return encoded + ((encoded+75)/76)*2
}

// limitsProvider names this account's limits for AttachmentLimitsForProvider.
func (g *Gmail) limitsProvider() string {
	if g.Server.IMAPHost == "" {
		return "gmail"
	}
	return "imap"
}

func (g *Gmail) AttachmentLimits() AttachmentLimits {
	return AttachmentLimitsForProvider(g.limitsProvider())
}

func (g *Gmail) ValidateDraft(from string, d Draft) error {
	return ValidateDraftForProvider(g.limitsProvider(), from, d)
}
