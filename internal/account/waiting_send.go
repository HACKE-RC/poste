package account

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"syscall"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

var ErrDraftNotReady = errors.New("draft is no longer queued or its send deadline has not arrived")

type WaitingSendReport struct{ Sent, Failed int }

// SendQueuedDraft is the only local queued delivery path. The job lock excludes
// other provider work. The storage-locked transition to sending arbitrates with
// discard before any network submission; an active send cannot be discarded.
func SendQueuedDraft(email, id string, expected DraftState, service mailbox.Service) (DraftRecord, error) {
	var record DraftRecord
	if expected != DraftStateQueued && expected != DraftStateWaiting {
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
		record, err = TransitionDraftRecord(email, id, expected, DraftStateSending, "")
		if err != nil {
			return err
		}
		from := strings.TrimPrefix(email, "microsoft:")
		if err = mailbox.ValidateDraft(service, from, record.Draft); err != nil {
			problem := err
			record, err = TransitionDraftRecord(email, id, DraftStateSending, DraftStateFailed, problem.Error())
			if err != nil {
				return err
			}
			return problem
		}
		sendErr := service.Send(record.Draft)
		if sendErr != nil {
			next := DraftStateFailed
			switch {
			case errors.Is(sendErr, mailbox.ErrDeliveryUncertain):
				next = DraftStateUncertain
			case expected == DraftStateWaiting && retryableSendError(sendErr):
				next = DraftStateWaiting
			}
			record, err = TransitionDraftRecord(email, id, DraftStateSending, next, sendErr.Error())
			if err != nil {
				return errors.Join(sendErr, fmt.Errorf("could not persist delivery result: %w", err))
			}
			return sendErr
		}
		record, err = TransitionDraftRecord(email, id, DraftStateSending, DraftStateSent, "")
		if err != nil {
			return fmt.Errorf("%w: message sent but receipt could not be saved: %v", mailbox.ErrDeliveryUncertain, err)
		}
		return nil
	})
	return record, err
}

// retryableSendError reports errors known to happen before delivery commits
// (offline, network unreachable/timeout, temporary 4xx SMTP rejection).
// Uncertain deliveries are never retryable.
func retryableSendError(err error) bool {
	if err == nil || errors.Is(err, mailbox.ErrDeliveryUncertain) {
		return false
	}
	if errors.Is(err, mailbox.ErrOffline) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var protoErr *textproto.Error
	if errors.As(err, &protoErr) {
		return protoErr.Code >= 400 && protoErr.Code < 500
	}
	return false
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
		if record.State != DraftStateWaiting || record.SendAt.After(time.Now()) {
			continue
		}
		result, err := SendQueuedDraft(email, record.ID, DraftStateWaiting, service)
		if errors.Is(err, ErrDraftBusy) || errors.Is(err, ErrDraftNotReady) {
			continue
		}
		if result.State == DraftStateSent {
			report.Sent++
		} else if result.State == DraftStateFailed || result.State == DraftStateUncertain {
			report.Failed++
		}
		if err != nil {
			problems = append(problems, err)
		}
	}
	return report, errors.Join(problems...)
}
