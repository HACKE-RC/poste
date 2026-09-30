package account

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"poste/internal/mailbox"
)

var ErrDraftNotReady = errors.New("draft is no longer queued or its send deadline has not arrived")

type WaitingSendReport struct{ Sent, Failed int }

// SendQueuedDraft is the only local queued delivery path. The job lock excludes
// other provider work. The storage-locked transition to sending arbitrates with
// discard before any network submission; an active send cannot be discarded.
func SendQueuedDraft(email, id, expected string, service mailbox.Service) (DraftRecord, error) {
	var record DraftRecord
	if expected != "queued" && expected != "waiting" {
		return record, ErrDraftNotReady
	}
	err := WithDraftLock(email, id, func() error {
		var err error
		record, err = LoadDraftRecord(email, id)
		if err != nil {
			return err
		}
		if record.State != expected || record.SendAt.After(time.Now()) {
			return ErrDraftNotReady
		}
		record, err = TransitionDraftRecord(email, id, expected, "sending", "")
		if err != nil {
			return err
		}
		from := strings.TrimPrefix(email, "microsoft:")
		if err = mailbox.ValidateDraft(service, from, record.Draft); err != nil {
			problem := err
			record, err = TransitionDraftRecord(email, id, "sending", "failed", problem.Error())
			if err != nil {
				return err
			}
			return problem
		}
		sendErr := service.Send(record.Draft)
		if sendErr != nil {
			next := "failed"
			if errors.Is(sendErr, mailbox.ErrDeliveryUncertain) {
				next = "uncertain"
			}
			record, err = TransitionDraftRecord(email, id, "sending", next, sendErr.Error())
			if err != nil {
				return errors.Join(sendErr, fmt.Errorf("could not persist delivery result: %w", err))
			}
			return sendErr
		}
		record, err = TransitionDraftRecord(email, id, "sending", "sent", "")
		if err != nil {
			return fmt.Errorf("%w: message sent but receipt could not be saved: %v", mailbox.ErrDeliveryUncertain, err)
		}
		return nil
	})
	return record, err
}

// FlushWaitingSends transmits only messages explicitly queued until online.
// Existing undo-send and uncertain records never become automatic retries.
func FlushWaitingSends(email string, service mailbox.Service) (WaitingSendReport, error) {
	var report WaitingSendReport
	records, err := DraftRecords(email)
	if err != nil {
		return report, err
	}
	var problems []error
	for _, record := range records {
		if record.State != "waiting" || record.SendAt.After(time.Now()) {
			continue
		}
		result, err := SendQueuedDraft(email, record.ID, "waiting", service)
		if errors.Is(err, ErrDraftBusy) || errors.Is(err, ErrDraftNotReady) {
			continue
		}
		if result.State == "sent" {
			report.Sent++
		} else if result.State == "failed" || result.State == "uncertain" {
			report.Failed++
		}
		if err != nil {
			problems = append(problems, err)
		}
	}
	return report, errors.Join(problems...)
}
