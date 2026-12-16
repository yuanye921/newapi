package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Prevent an online recovery pass from racing a live refund or removing a
// file whose owner is still deciding whether SQL committed.
var settlementJournalMu sync.RWMutex

// Retries reconstructed from a journal may have different Go pointers but
// still own the same file. Only serialize writers to the same refund shard.
var refundApplyLocks [256]sync.Mutex

// RefundQuotaHold records both sides of a cancelled request before returning.
// An ambiguous SQL commit can be replayed using the exact same receipt IDs.
// The recovery file contains entity IDs and amounts only, never a token key.
func RefundQuotaHold(userID, walletAmount, tokenID int, tokenKey string, tokenAmount int) error {
	return NewQuotaRefund(userID, walletAmount, tokenID, tokenKey, tokenAmount).Apply()
}

// QuotaRefund is one immutable refund intent. A retry, including one after a
// lost COMMIT response, reuses its receipt IDs and its recovery file.
type QuotaRefund struct {
	applied                                    bool
	generation                                 string
	subscriptionID                             int
	cancellation                               *subscriptionCancellation
	taskAdjustment                             *taskQuotaAdjustment
	userID, walletAmount, tokenID, tokenAmount int
	tokenKey                                   string
}

func NewQuotaRefund(userID, walletAmount, tokenID int, tokenKey string, tokenAmount int) *QuotaRefund {
	return &QuotaRefund{generation: common.GetUUID(), userID: userID, walletAmount: walletAmount, tokenID: tokenID, tokenAmount: tokenAmount, tokenKey: tokenKey}
}

func NewSubscriptionQuotaRefund(subscriptionID, amount, tokenID int, tokenKey string, tokenAmount int) *QuotaRefund {
	return &QuotaRefund{generation: common.GetUUID(), subscriptionID: subscriptionID, walletAmount: amount, tokenID: tokenID, tokenKey: tokenKey, tokenAmount: tokenAmount}
}

// Only partial refunds change the final amount of an existing task.
type taskQuotaAdjustment struct {
	ID     int64 `json:"id"`
	Target int   `json:"target"`
}

func (task *Task) RefundQuotaTo(subscriptionID, target int) error {
	if target < 0 || target >= task.Quota || task.Quota > common.MaxQuota {
		return errors.New("invalid task refund target")
	}
	var adjustment *taskQuotaAdjustment
	var reference string
	if task.ID > 0 {
		reference = fmt.Sprintf("task:%d:%s:%d:%d", task.ID, task.TaskID, task.Quota, target)
		if target > 0 {
			adjustment = &taskQuotaAdjustment{ID: task.ID, Target: target}
		}
	}
	return refundTaskCharge(reference, task.UserId, subscriptionID, task.PrivateData.TokenId, task.Quota-target, adjustment)
}

func (task *Midjourney) RefundQuota() error {
	reference := fmt.Sprintf("mj:%d:%s", task.Id, task.MjId)
	return refundTaskCharge(reference, task.UserId, task.SubscriptionId, task.TokenId, task.Quota, nil)
}

// Use the same receipt on a polling retry. A failed token lookup must not
// prevent writing the refund journal.
func refundTaskCharge(reference string, userID, subscriptionID, tokenID, amount int, adjustment *taskQuotaAdjustment) error {
	if amount <= 0 || amount > common.MaxQuota || userID <= 0 || subscriptionID < 0 || tokenID < 0 {
		return errors.New("invalid task refund")
	}
	var token Token
	tokenAmount := 0
	if tokenID > 0 {
		tokenAmount = amount
		if common.RedisEnabled {
			_ = DB.Unscoped().Select(commonKeyCol).First(&token, tokenID).Error
		}
	}
	var refund *QuotaRefund
	if subscriptionID > 0 {
		refund = NewSubscriptionQuotaRefund(subscriptionID, amount, tokenID, token.Key, tokenAmount)
	} else {
		refund = NewQuotaRefund(userID, amount, tokenID, token.Key, tokenAmount)
	}
	if reference != "" {
		digest := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%d:%s", userID, subscriptionID, tokenID, reference)))
		refund.generation = fmt.Sprintf("task-%x", digest[:16])
	}
	refund.taskAdjustment = adjustment
	return refund.Apply()
}

// Keep the token and the request marker in one entry so recovery can never
// split a cancelled request into two independent credits.
type subscriptionCancellation struct {
	RequestID   string `json:"request_id"`
	PreConsumed int64  `json:"pre_consumed"`
	TokenID     int    `json:"token_id,omitempty"`
	TokenAmount int    `json:"token_amount,omitempty"`
}

func NewSubscriptionCancellation(requestID string, subscriptionID int, preConsumed int64, extra, tokenID int, tokenKey string, tokenAmount int) *QuotaRefund {
	amount := 0
	if subscriptionID > 0 && preConsumed > 0 && extra >= 0 && extra <= common.MaxQuota && preConsumed <= int64(common.MaxQuota-extra) {
		amount = int(preConsumed) + extra
	}
	r := NewSubscriptionQuotaRefund(subscriptionID, amount, tokenID, tokenKey, tokenAmount)
	r.cancellation = &subscriptionCancellation{RequestID: requestID, PreConsumed: preConsumed, TokenID: tokenID, TokenAmount: tokenAmount}
	return r
}

// A refund has at most two sides. Validate both before exposing either one
// to readers. Callers hold batchItemsMu.
func pendingRefundItemsLocked(items []batchFlushItem) ([]batchFlushItem, error) {
	pending := make([]batchFlushItem, 0, len(items))
	for _, item := range items {
		found := false
		for _, current := range batchInFlightItems {
			if current.BatchId != item.BatchId {
				continue
			}
			if !sameBatchFlushItemPayload(current, item) || current.RefundGroup != item.RefundGroup {
				return nil, errBatchPayloadConflict
			}
			found = true
		}
		if !found {
			pending = append(pending, item)
		}
	}
	return pending, nil
}

func (r *QuotaRefund) Apply() error {
	// A receipt deduplicates SQL writes, but a private queue also contributes
	// to spendable balances before SQL sees it. Publish this intent only once.
	mu := &refundApplyLocks[crc32.ChecksumIEEE([]byte(r.generation))%uint32(len(refundApplyLocks))]
	mu.Lock()
	defer mu.Unlock()
	if r.applied {
		return nil
	}
	userID, walletAmount, tokenID, tokenKey, tokenAmount := r.userID, r.walletAmount, r.tokenID, r.tokenKey, r.tokenAmount
	if walletAmount < 0 || tokenAmount < 0 {
		return errors.New("negative quota refund")
	}
	generation := r.generation
	var items []batchFlushItem
	if r.cancellation != nil {
		items = append(items, batchFlushItem{BatchId: generation + "-" + batchItemKindCancel, Kind: batchItemKindCancel, TargetId: r.subscriptionID, QuotaDelta: walletAmount, Cancellation: r.cancellation})
	} else if walletAmount > 0 && r.subscriptionID != 0 {
		items = append(items, batchFlushItem{BatchId: generation + "-subscription", Kind: batchItemKindSubscription, TargetId: r.subscriptionID, QuotaDelta: walletAmount})
	} else if walletAmount > 0 {
		items = append(items, batchFlushItem{BatchId: generation + "-user", Kind: batchItemKindUser, TargetId: userID, QuotaDelta: walletAmount})
	}
	if tokenAmount > 0 && r.cancellation == nil {
		items = append(items, batchFlushItem{BatchId: generation + "-token", Kind: batchItemKindToken, TargetId: tokenID, QuotaDelta: tokenAmount})
	}
	if len(items) == 0 {
		return nil
	}
	items[0].TaskAdjustment = r.taskAdjustment
	for i := range items {
		items[i].RefundGroup = generation
		if err := validateBatchFlushItem(items[i]); err != nil {
			return err
		}
	}

	settlementJournalMu.RLock()
	defer settlementJournalMu.RUnlock()
	path := getBatchJournalPath() + ".pending.refund-" + generation
	if isCorruptJournalPath(path) {
		return errBatchPayloadConflict
	}
	saved, exists, err := loadAndValidateJournalFile(path)
	if err != nil {
		return err
	}
	if exists {
		if len(saved) != len(items) {
			return errBatchPayloadConflict
		}
		for i := range items {
			if !sameBatchFlushItemPayload(saved[i], items[i]) || saved[i].RefundGroup != generation {
				return errBatchPayloadConflict
			}
		}
	}
	batchItemsMu.Lock()
	_, err = pendingRefundItemsLocked(items)
	batchItemsMu.Unlock()
	if err != nil {
		return err
	}
	var journalErr error
	if !exists {
		journalErr = writeBatchJournal(path, items)
	}
	batchAdmission.RLock()
	// A private queue cannot release funds held across nodes. In shared
	// mode commit both credits together before making the refund visible.
	queued := shouldUseBatchQueue() && journalErr == nil && !common.RedisEnabled && r.subscriptionID == 0
	if queued {
		batchItemsMu.Lock()
		var pending []batchFlushItem
		pending, err = pendingRefundItemsLocked(items)
		if err == nil {
			batchInFlightItems = append(batchInFlightItems, pending...)
			batchJournalPersisted.Store(true)
		}
		batchItemsMu.Unlock()
	}
	batchAdmission.RUnlock()
	if err != nil {
		markCorruptJournalPath(path)
		return err
	}
	if !queued {
		err = applyRefundItems(items)
	}
	// A commit may have succeeded even when the driver returned an error.
	if common.RedisEnabled {
		if walletAmount > 0 && r.subscriptionID == 0 {
			if err := invalidateUserCache(userID); err != nil {
				markUserRedisDirty(userID)
			}
		}
		if tokenAmount > 0 {
			if tokenKey == "" {
				markTokenRedisDirty(tokenID)
			} else if err := invalidateTokenCache(tokenID, tokenKey); err != nil {
				markTokenRedisDirtyWithKey(tokenID, tokenKey)
			}
		}
	}
	if err != nil {
		batchLastErrVal.Store("refund transaction failed")
		if journalErr != nil {
			return errors.Join(err, journalErr)
		}
		batchJournalPersisted.Store(true)
		return fmt.Errorf("refund saved for recovery at %s: %w", path, err)
	}
	if !queued && journalErr == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			batchJournalPersisted.Store(true)
			common.SysError("refund committed but failed to clean up journal: " + err.Error())
		}
	}
	r.applied = true
	return nil
}

func refundTokenTx(tx *gorm.DB, batchID string, id, amount int) error {
	err := increaseTokenQuotaWithDB(tx, id, amount)
	if errors.Is(err, errBatchTargetNotFound) {
		return auditMissingBatchTarget(tx, batchID, batchItemKindToken, id)
	}
	return err
}

func applyRefundItems(items []batchFlushItem) error {
	if err := ensureBatchIdempotencyReady(DB); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		for _, it := range items {
			rec := BatchUpdateRecord{BatchId: it.BatchId, Payload: batchFlushItemDigest(it), CreatedAt: common.GetTimestamp()}
			var existing BatchUpdateRecord
			result := tx.Where("batch_id = ?", it.BatchId).Limit(1).Find(&existing)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 0 {
				if existing.Payload != rec.Payload {
					return errBatchPayloadConflict
				}
				continue
			}
			if err := tx.Create(&rec).Error; err != nil {
				return err
			}
			if a := it.TaskAdjustment; a != nil {
				// A retry must never overwrite a later adjustment or recreate a
				// deleted task. The original amount is known from the receipt.
				if err := tx.Model(&Task{}).Where("id = ? AND quota = ?", a.ID, a.Target+it.QuotaDelta).
					Update("quota", a.Target).Error; err != nil {
					return err
				}
			}
			if it.Kind == batchItemKindCancel {
				if err := refundSubscriptionPreConsumeTx(tx, it.Cancellation.RequestID, &it); err != nil {
					return err
				}
				continue
			}
			if it.Kind == batchItemKindSubscription {
				err := postConsumeSubscriptionDeltaTx(tx, it.TargetId, -int64(it.QuotaDelta))
				if errors.Is(err, gorm.ErrRecordNotFound) {
					err = auditMissingBatchTarget(tx, it.BatchId, it.Kind, it.TargetId)
				}
				if err != nil {
					return err
				}
				continue
			}
			if it.Kind == batchItemKindToken {
				if err := refundTokenTx(tx, it.BatchId, it.TargetId, it.QuotaDelta); err != nil {
					return err
				}
				continue
			}
			if it.Kind != batchItemKindUser {
				return errBatchPayloadConflict
			}
			result = tx.Unscoped().Model(&User{}).Where("id = ?", it.TargetId).Update("quota", gorm.Expr("quota + ?", it.QuotaDelta))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				if err := auditMissingBatchTarget(tx, it.BatchId, it.Kind, it.TargetId); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// RecordSettlementUsage separates the upstream cost from the customer charge.
// When direct settlement failed the same outage may affect the counters.
// Persist those two receipts before trying SQL, without replaying any charge.
func RecordSettlementUsage(userID, channelID, charged, cost int, settlementErr error) {
	if settlementErr == nil || shouldUseBatchQueue() {
		if userID > 0 && charged >= 0 {
			UpdateUserUsedQuotaAndRequestCount(userID, charged)
		}
		if channelID > 0 && cost > 0 {
			UpdateChannelUsedQuota(channelID, cost)
		}
		return
	}
	generation := common.GetUUID()
	var items []batchFlushItem
	if userID > 0 && charged >= 0 {
		items = append(items, batchFlushItem{BatchId: generation + "-usage", Kind: batchItemKindUser, TargetId: userID, UsedDelta: charged, RequestDelta: 1})
	}
	if channelID > 0 && cost > 0 {
		items = append(items, batchFlushItem{BatchId: generation + "-channel", Kind: batchItemKindChannel, TargetId: channelID, QuotaDelta: cost})
	}
	if len(items) == 0 {
		return
	}
	for _, it := range items {
		if err := validateBatchFlushItem(it); err != nil {
			common.SysError("invalid settlement usage: " + err.Error())
			return
		}
	}
	settlementJournalMu.RLock()
	defer settlementJournalMu.RUnlock()
	path := getBatchJournalPath() + ".pending.usage-" + generation
	journalErr := writeBatchJournal(path, items)
	var failed error
	for _, item := range items {
		if err := executeBatchFlushItem(item); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	if failed != nil {
		batchJournalPersisted.Store(true)
		batchLastErrVal.Store("failed to post settlement usage")
		common.SysError("settlement usage recovery: " + errors.Join(failed, journalErr).Error())
		return
	}
	if journalErr == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			batchJournalPersisted.Store(true)
			common.SysError("settlement usage journal cleanup: " + err.Error())
		}
	}
}

func isSettlementJournal(path string) bool {
	base := getBatchJournalPath() + ".pending."
	return strings.HasPrefix(path, base+"refund-") || strings.HasPrefix(path, base+"usage-") || strings.HasPrefix(path, base+"void-")
}

// Retry only independent settlement files. A live WAL contains references to
// admitted debits and must never be merged by the online retry loop.
func retrySettlementJournal(path string) error {
	base := getBatchJournalPath() + ".pending."
	refund := strings.HasPrefix(path, base+"refund-")
	if !isSettlementJournal(path) {
		return nil
	}
	items, exists, err := loadAndValidateJournalFile(path)
	if err != nil || !exists {
		return err
	}
	committed, err := queryCommittedBatchPayloads(items)
	if err != nil {
		return err
	}
	pending := false
	for _, it := range items {
		if saved, ok := committed[it.BatchId]; ok {
			if saved != batchFlushItemDigest(it) {
				return errBatchPayloadConflict
			}
			continue
		}
		pending = true
	}
	if !pending {
		// An earlier commit may have succeeded without returning to Apply.
		if refund && common.RedisEnabled {
			invalidateReplayedCacheEntities(items)
		}
		return nil
	}
	if refund {
		for _, it := range items {
			if it.QuotaDelta <= 0 || it.SharedQuota || it.UsedDelta != 0 || it.RequestDelta != 0 || it.Kind == batchItemKindChannel {
				return errBatchPayloadConflict
			}
		}
		if err := applyRefundItems(items); err != nil {
			return err
		}
		if common.RedisEnabled {
			invalidateReplayedCacheEntities(items)
		}
		return nil
	}
	var failures error
	for _, it := range items {
		if _, ok := committed[it.BatchId]; !ok {
			failures = errors.Join(failures, executeBatchFlushItem(it))
		}
	}
	return failures
}
