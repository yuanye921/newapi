package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Each shared balance change has an immutable SQL identity, including
// refunds. Another node can settle a stale hold without the owner's disk.
type BatchQuotaHold struct {
	BatchId   string `gorm:"primaryKey;type:varchar(64)"`
	Kind      string `gorm:"type:varchar(16);not null;default:''"`
	TargetId  int    `gorm:"not null;default:0"`
	Amount    int64  `gorm:"not null"`
	CreatedAt int64  `gorm:"index;not null;default:0"`
	// Legacy rows already represent accepted charges.
	AwaitingApproval bool
}

// The SQL row covers all nodes' shared mutations, including this node's.
// Only private changes and reservations not yet in SQL are additional.
func availableQuotaDelta(reserved int64, local, inTransit int) int {
	return local - int(reserved) - inTransit
}

// Protected by batchItemsMu. These items already affect batch_reserved and
// must never be aggregated into the private balance delta maps.
var pendingSharedQuota []batchFlushItem

func recordSharedQuotaDelta(item batchFlushItem, minAfter *int) error {
	if err := ensureBatchIdempotencyReady(DB); err != nil {
		return err
	}
	amount := -int64(item.QuotaDelta)
	hold := BatchQuotaHold{BatchId: item.BatchId, Kind: item.Kind, TargetId: item.TargetId, Amount: amount, CreatedAt: common.GetTimestamp(), AwaitingApproval: minAfter != nil}
	commitAttempted := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		table := "users"
		if item.Kind == batchItemKindToken {
			table = "tokens"
		}
		q := tx.Table(table).Where("id = ?", item.TargetId)
		if minAfter != nil {
			q = q.Where("deleted_at IS NULL")
			if item.Kind == batchItemKindToken {
				q = q.Where("status = ? AND (unlimited_quota = ? OR remain_quota - batch_reserved >= ?)", common.TokenStatusEnabled, true, amount+int64(*minAfter))
			} else {
				q = q.Where("status = ? AND quota - batch_reserved >= ?", common.UserStatusEnabled, amount+int64(*minAfter))
			}
		}
		r := q.UpdateColumn("batch_reserved", gorm.Expr("batch_reserved + ?", amount))
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected == 0 {
			if minAfter == nil {
				return errBatchTargetNotFound
			}
			if item.Kind == batchItemKindToken {
				return ErrInsufficientTokenQuota
			}
			return ErrInsufficientUserQuota
		}
		if err := tx.Create(&hold).Error; err != nil {
			return err
		}
		commitAttempted = true
		return nil
	})
	if !commitAttempted {
		return err
	}
	if err != nil {
		// A lost COMMIT may still have frozen the balance. Until admission is
		// confirmed, both the WAL and a peer's expiry worker must release it.
		var stored BatchQuotaHold
		result := DB.Where("batch_id = ?", item.BatchId).Limit(1).Find(&stored)
		if result.Error != nil || result.RowsAffected != 1 || stored.Kind != item.Kind || stored.TargetId != item.TargetId || stored.Amount != amount {
			if isBatchRecordCommitted(item) {
				return nil
			}
			batchLastErrVal.Store("shared quota commit could not be confirmed")
			return fmt.Errorf("unconfirmed shared quota %s: %w", item.BatchId, err)
		}
		if !stored.AwaitingApproval {
			return nil
		}
	}
	if !hold.AwaitingApproval {
		return nil
	}

	// A conditional update races safely with expiry. Only one can win.
	approved := DB.Session(&gorm.Session{SkipDefaultTransaction: true}).Model(&BatchQuotaHold{}).
		Where("batch_id = ? AND awaiting_approval = ?", item.BatchId, true).UpdateColumn("awaiting_approval", false)
	if approved.Error == nil {
		if approved.RowsAffected == 1 {
			return nil
		}
		return fmt.Errorf("shared quota expired before admission: %s", item.BatchId)
	}
	var stored BatchQuotaHold
	read := DB.Where("batch_id = ?", item.BatchId).Limit(1).Find(&stored)
	if read.Error == nil && read.RowsAffected == 1 && stored.Kind == item.Kind && stored.TargetId == item.TargetId && stored.Amount == amount && !stored.AwaitingApproval {
		return nil
	}
	// The approval statement itself may also lose its reply. Preserve an
	// explicit reversal, even if a peer posts the hold before this node returns.
	void := batchFlushItem{BatchId: "v-" + item.BatchId, Kind: batchItemKindVoid, TargetId: item.TargetId, QuotaDelta: -item.QuotaDelta}
	path := getBatchJournalPath() + ".pending.void-" + item.BatchId
	writeErr := writeBatchJournal(path, []batchFlushItem{void})
	if writeErr != nil {
		// Keep the reversal retryable even if its dedicated file could not
		// be created. Shutdown will include it in the regular snapshot.
		batchItemsMu.Lock()
		batchInFlightItems = append(batchInFlightItems, void)
		batchItemsMu.Unlock()
	}
	batchJournalPersisted.Store(true)
	batchLastErrVal.Store("shared quota admission could not be confirmed")
	return fmt.Errorf("unconfirmed shared quota admission %s: %w", item.BatchId, errors.Join(approved.Error, writeErr))
}

// Removing the provisional row and unlocking its balance are one operation.
// A peer that approved or already released the hold wins the conditional delete.
func releaseProvisionalHold(hold BatchQuotaHold) error {
	if !hold.AwaitingApproval || hold.Amount <= 0 || hold.TargetId <= 0 ||
		(hold.Kind != batchItemKindToken && hold.Kind != batchItemKindUser) ||
		!strings.HasSuffix(hold.BatchId, fmt.Sprintf("-%s-%d", hold.Kind, hold.TargetId)) {
		return errBatchPayloadConflict
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Where("batch_id = ? AND awaiting_approval = ?", hold.BatchId, true).Delete(&BatchQuotaHold{})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		table := "users"
		if hold.Kind == batchItemKindToken {
			table = "tokens"
		}
		res = tx.Table(table).Where("id = ?", hold.TargetId).UpdateColumn("batch_reserved", gorm.Expr("batch_reserved - ?", hold.Amount))
		if res.Error == nil && res.RowsAffected != 1 {
			return auditMissingBatchTarget(tx, "", hold.Kind, hold.TargetId)
		}
		return res.Error
	})
	if err == nil {
		invalidateReplayedCacheEntities([]batchFlushItem{{Kind: hold.Kind, TargetId: hold.TargetId}})
	}
	return err
}

// A reversal only credits funds if the matching debit was actually posted.
// Otherwise it just drops the frozen amount. The reversal receipt is committed
// in the same transaction and makes a second replay a no-op.
func reverseSharedAdmission(item batchFlushItem) error {
	debitID := strings.TrimPrefix(item.BatchId, "v-")
	kind, table := batchItemKindUser, "users"
	if strings.HasSuffix(debitID, fmt.Sprintf("-token-%d", item.TargetId)) {
		kind, table = batchItemKindToken, "tokens"
	} else if !strings.HasSuffix(debitID, fmt.Sprintf("-user-%d", item.TargetId)) {
		return errBatchPayloadConflict
	}
	debit := batchFlushItem{BatchId: debitID, Kind: kind, TargetId: item.TargetId, QuotaDelta: -item.QuotaDelta, SharedQuota: true}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var row struct{ Id int }
		target := lockForUpdate(tx).Table(table).Select("id").Where("id = ?", item.TargetId).Limit(1).Find(&row)
		if target.Error != nil {
			return target.Error
		}
		missing := target.RowsAffected == 0
		var receipt BatchUpdateRecord
		prior := tx.Where("batch_id = ?", item.BatchId).Limit(1).Find(&receipt)
		if prior.Error != nil {
			return prior.Error
		}
		if prior.RowsAffected > 0 {
			if receipt.Payload != batchFlushItemDigest(item) {
				return errBatchPayloadConflict
			}
			return nil
		}
		res := tx.Where("batch_id = ?", debitID).Limit(1).Find(&receipt)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 0 {
			if receipt.Payload != batchFlushItemDigest(debit) {
				return errBatchPayloadConflict
			}
			if !missing && kind == batchItemKindUser {
				if err := tx.Table(table).Where("id = ?", item.TargetId).UpdateColumn("quota", gorm.Expr("quota + ?", item.QuotaDelta)).Error; err != nil {
					return err
				}
			} else if !missing {
				if err := increaseTokenQuotaWithDB(tx, item.TargetId, item.QuotaDelta); err != nil {
					return err
				}
			}
		} else {
			var held BatchQuotaHold
			res := lockForUpdate(tx).Where("batch_id = ?", debitID).Limit(1).Find(&held)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 0 {
				if held.Amount != int64(item.QuotaDelta) || held.Kind != kind || held.TargetId != item.TargetId {
					return errBatchPayloadConflict
				}
				if err := tx.Table(table).Where("id = ?", item.TargetId).UpdateColumn("batch_reserved", gorm.Expr("batch_reserved - ?", held.Amount)).Error; err != nil {
					return err
				}
				if err := tx.Delete(&held).Error; err != nil {
					return err
				}
			}
		}
		if err := tx.Create(&BatchUpdateRecord{BatchId: item.BatchId, Payload: batchFlushItemDigest(item), CreatedAt: common.GetTimestamp()}).Error; err != nil {
			return err
		}
		if missing {
			return auditMissingBatchTarget(tx, item.BatchId, kind, item.TargetId)
		}
		return nil
	})
	if err == nil {
		invalidateReplayedCacheEntities([]batchFlushItem{debit})
	}
	return err
}

// An immutable hold can be settled by any worker after a grace period. The
// receipt and hold removal are transactional, so a late owner is harmless.
func settleExpiredQuotaHolds(now int64) error {
	if DB == nil {
		return nil
	}
	if err := ensureBatchIdempotencyReady(DB); err != nil {
		return err
	}
	cutoff := now - max(int64(300), int64(common.BatchUpdateInterval)*3)
	var holds []BatchQuotaHold
	if err := DB.Where("created_at <= ?", cutoff).Order("created_at, batch_id").Limit(256).Find(&holds).Error; err != nil {
		return err
	}
	var firstErr error
	for _, hold := range holds {
		if hold.AwaitingApproval {
			if err := releaseProvisionalHold(hold); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if hold.CreatedAt == 0 && hold.Kind == "" {
			// IDs written before the schema upgrade already encode the owner.
			parts := strings.Split(hold.BatchId, "-")
			if len(parts) < 3 {
				if firstErr == nil {
					firstErr = fmt.Errorf("unknown legacy hold %s", hold.BatchId)
				}
				continue
			}
			id, err := strconv.Atoi(parts[len(parts)-1])
			kind := parts[len(parts)-2]
			if err != nil || id <= 0 || (kind != batchItemKindUser && kind != batchItemKindToken) {
				if firstErr == nil {
					firstErr = fmt.Errorf("invalid legacy hold %s", hold.BatchId)
				}
				continue
			}
			if err := DB.Model(&BatchQuotaHold{}).Where("batch_id = ? AND created_at = 0", hold.BatchId).Updates(map[string]any{"kind": kind, "target_id": id, "created_at": now}).Error; err != nil {
				return err
			}
			continue
		}
		if hold.Amount == 0 {
			if err := DB.Where("batch_id = ? AND amount = 0", hold.BatchId).Delete(&BatchQuotaHold{}).Error; err != nil {
				return err
			}
			continue
		}
		item := batchFlushItem{BatchId: hold.BatchId, Kind: hold.Kind, TargetId: hold.TargetId, QuotaDelta: -int(hold.Amount), SharedQuota: true}
		if (item.Kind != batchItemKindUser && item.Kind != batchItemKindToken) || !strings.HasSuffix(item.BatchId, fmt.Sprintf("-%s-%d", item.Kind, item.TargetId)) {
			if firstErr == nil {
				firstErr = fmt.Errorf("invalid shared quota target %s", item.BatchId)
			}
			continue
		}
		if err := executeBatchFlushItem(item); err != nil && !isBatchRecordCommitted(item) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		invalidateReplayedCacheEntities([]batchFlushItem{item})
	}
	return firstErr
}

// Called inside the same transaction as the receipt and actual balance change.
// Legacy journals and direct refund files have no shared reservation.
func releaseSharedQuotaHold(tx *gorm.DB, item batchFlushItem) error {
	if item.Kind == batchItemKindChannel || item.QuotaDelta == 0 {
		return nil
	}
	var hold BatchQuotaHold
	res := tx.Session(&gorm.Session{NewDB: true}).Where("batch_id = ?", item.BatchId).Limit(1).Find(&hold)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 && !item.SharedQuota {
		return nil
	}
	if res.RowsAffected == 0 || hold.AwaitingApproval || hold.Amount != -int64(item.QuotaDelta) || (hold.Kind != "" && (hold.Kind != item.Kind || hold.TargetId != item.TargetId)) {
		return fmt.Errorf("%w: shared quota mismatch for %s", errBatchPayloadConflict, item.BatchId)
	}
	table := "users"
	if item.Kind == batchItemKindToken {
		table = "tokens"
	}
	if err := tx.Session(&gorm.Session{NewDB: true}).Table(table).Where("id = ?", item.TargetId).
		UpdateColumn("batch_reserved", gorm.Expr("batch_reserved - ?", hold.Amount)).Error; err != nil {
		return err
	}
	return tx.Session(&gorm.Session{NewDB: true}).Delete(&hold).Error
}

// A process can exit between syncing its local file and committing the SQL
// reservation. Resolve the file's references against a live hold, or against
// the final receipt if it already settled. Non-quota fields remain subject to
// full payload verification, as do legacy files containing explicit deltas.
func reconcileJournalHolds(items []batchFlushItem) error {
	var shared []batchFlushItem
	for _, item := range items {
		if item.SharedQuota {
			shared = append(shared, item)
		}
	}
	if len(shared) == 0 {
		return nil
	}
	if DB == nil {
		return fmt.Errorf("database unavailable for quota journal verification")
	}
	receipts, err := queryCommittedBatchPayloads(shared)
	if err != nil {
		return err
	}
	amounts := make(map[string]int64, len(shared))
	for len(shared) > 0 {
		n := min(len(shared), 500)
		ids := make([]string, 0, n)
		for _, item := range shared[:n] {
			ids = append(ids, item.BatchId)
		}
		var holds []BatchQuotaHold
		if err := DB.Where("batch_id IN ?", ids).Find(&holds).Error; err != nil {
			return err
		}
		for _, hold := range holds {
			if hold.AwaitingApproval {
				if err := releaseProvisionalHold(hold); err != nil {
					return err
				}
				continue
			}
			amounts[hold.BatchId] = hold.Amount
		}
		shared = shared[n:]
	}
	for i, item := range items {
		if !item.SharedQuota {
			continue
		}
		if !strings.HasSuffix(item.BatchId, fmt.Sprintf("-%s-%d", item.Kind, item.TargetId)) {
			return fmt.Errorf("shared quota journal target mismatch: %s", item.BatchId)
		}
		if payload, ok := receipts[item.BatchId]; ok {
			fields := strings.Split(payload, ":")
			if len(fields) != 5 {
				return fmt.Errorf("invalid shared quota receipt %s", item.BatchId)
			}
			amount, err := strconv.Atoi(fields[2])
			if err != nil {
				return fmt.Errorf("invalid shared quota amount %s: %w", item.BatchId, err)
			}
			items[i].QuotaDelta = amount
			if batchFlushItemDigest(items[i]) != payload {
				return fmt.Errorf("%w: %s", errBatchPayloadConflict, item.BatchId)
			}
		} else {
			items[i].QuotaDelta = -int(amounts[item.BatchId])
		}
	}
	return nil
}
