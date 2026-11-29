package notify

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"
)

const maxDeliveryReceipts = 4096

type deliveryReceipt struct {
	ID           uint32    `json:"id"`
	PendingUntil time.Time `json:"pending_until,omitempty"`
}

type receiptStore map[string]deliveryReceipt

// Acknowledge releases a successful delivery receipt only after the caller has
// durably committed its own completion state. It is safe to repeat and safe for
// keys which were never delivered. Unacknowledged successes never expire.
func Acknowledge(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	directory, err := privateDirectory("")
	if err != nil {
		return err
	}
	return acknowledgeReceipt(ctx, directory, key)
}

func deliveryLock(key string) string {
	// Fixed persistent lock inodes: bounded files without ever unlinking a lock
	// another process may still hold. Unrelated shards deliver concurrently.
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("delivery-%02d", int(sum[0])%32)
}

func updateReceipts(ctx context.Context, directory string, update func(receiptStore) error) error {
	return withLock(ctx, directory, "receipts", func() error {
		path := filepath.Join(directory, "receipts.json")
		receipts := receiptStore{}
		if err := readJSON(path, &receipts); err != nil && !os.IsNotExist(err) {
			return err
		}
		before := maps.Clone(receipts)
		now := time.Now()
		for key, receipt := range receipts {
			// Only abandoned reservations expire, never an accepted side effect.
			if receipt.ID == 0 && !now.Before(receipt.PendingUntil) {
				delete(receipts, key)
			}
		}
		if err := update(receipts); err != nil {
			return err
		}
		if maps.Equal(before, receipts) {
			return nil
		}
		return atomicJSON(path, receipts)
	})
}

func reserveReceipt(ctx context.Context, directory, key string) (delivered bool, err error) {
	err = updateReceipts(ctx, directory, func(receipts receiptStore) error {
		hash := digest(key)
		if receipt := receipts[hash]; receipt.ID != 0 {
			delivered = true
			return nil
		}
		if _, exists := receipts[hash]; !exists && len(receipts) >= maxDeliveryReceipts {
			return errors.New("notification receipt storage is full; pending completions must be acknowledged before delivering more")
		}
		receipts[hash] = deliveryReceipt{PendingUntil: time.Now().Add(time.Minute)}
		return nil
	})
	return delivered, err
}

func completeReceipt(ctx context.Context, directory, key string, id uint32) error {
	return updateReceipts(ctx, directory, func(receipts receiptStore) error {
		hash := digest(key)
		if _, exists := receipts[hash]; !exists {
			return errors.New("notification delivery reservation expired")
		}
		receipts[hash] = deliveryReceipt{ID: id}
		return nil
	})
}

func releaseReservation(ctx context.Context, directory, key string) error {
	return updateReceipts(ctx, directory, func(receipts receiptStore) error {
		hash := digest(key)
		if receipts[hash].ID == 0 {
			delete(receipts, hash)
		}
		return nil
	})
}

func acknowledgeReceipt(ctx context.Context, directory, key string) error {
	if key == "" {
		return nil
	}
	return withLock(ctx, directory, deliveryLock(key), func() error {
		return updateReceipts(ctx, directory, func(receipts receiptStore) error {
			delete(receipts, digest(key))
			return nil
		})
	})
}
