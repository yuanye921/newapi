package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A missing token is not a zero balance. An admitted request still owes its
// funding source, but no token should be recreated or credited on rollback.
var ErrSettlementTokenMissing = errors.New("settlement token was physically deleted")

type settlementToken struct {
	id         int
	key        string
	invalidate bool
}

// ChargeWalletTaskDelta posts the two sides of a completed task together.
func ChargeWalletTaskDelta(userID, tokenID, delta int) error {
	if userID <= 0 || tokenID < 0 || delta <= 0 || delta > common.MaxQuota {
		return errors.New("invalid task debit")
	}
	key := settlementToken{id: tokenID}
	err := runWalletTokenTransaction(userID, tokenID, true, func(tx *gorm.DB, _ int64) error {
		result := tx.Unscoped().Model(&User{}).Where("id = ?", userID).Update("quota", gorm.Expr("quota - ?", delta))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errBatchTargetNotFound
		}
		if tokenID > 0 {
			if _, err := key.debit(tx, userID, delta, 0, true, true); err != nil && !errors.Is(err, ErrSettlementTokenMissing) {
				return err
			}
		}
		return nil
	})
	_ = InvalidateUserCache(userID)
	if key.invalidate && key.key != "" {
		getOrInitSeqCounter(&tokenMutationSeqs, tokenID).Add(2)
		if invalidateTokenCache(tokenID, key.key) != nil {
			markTokenRedisDirtyWithKey(tokenID, key.key)
		}
	}
	return err
}

// run serializes a direct debit with local batch admissions. The caller locks
// its subscription first, then updates the token on the same connection.
func (t *settlementToken) run(fn func(*gorm.DB) error) error {
	if t == nil {
		return DB.Transaction(fn)
	}
	err := runLockedTokenTransaction(t.id, fn)
	if t.invalidate && common.RedisEnabled && t.key != "" {
		if delErr := invalidateTokenCache(t.id, t.key); delErr != nil {
			markTokenRedisDirty(t.id)
		}
	}
	return err
}

func runLockedTokenTransaction(id int, fn func(*gorm.DB) error) error {
	if id <= 0 {
		return ErrTokenInvalid
	}
	if !common.RedisEnabled && common.BatchUpdateEnabled {
		mu := lockQuotaShard(id)
		defer mu.Unlock()
		if err := ensureBatchIdempotencyReady(DB); err != nil {
			return err
		}
	}
	if hasUnflushedDebitOnShutdown(BatchUpdateTypeTokenQuota, id) {
		return errors.New("token debit pending during shutdown")
	}
	_, err := runWithDirectTokenMutationSeq(id, func() error { return DB.Transaction(fn) })
	return err
}

// Reserve requires a live token and the entire amount. Settlement applies the
// actual remaining limit when capped, or the full settled charge when uncapped,
// even when a token is disabled, exhausted or deleted.
func (t *settlementToken) debit(tx *gorm.DB, owner, requested, overdraft int, final, uncapped bool) (int, error) {
	if requested <= 0 {
		return 0, nil
	}
	db := tx
	if final {
		db = tx.Unscoped()
	}
	var token Token
	res := lockForUpdate(db).Where("id = ?", t.id).Limit(1).Find(&token)
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		if !final {
			return 0, ErrTokenInvalid
		}
		t.invalidate = true
		common.SysError(fmt.Sprintf("token %d physically deleted during settlement, charging funding source only", t.id))
		return 0, ErrSettlementTokenMissing
	}
	if (owner > 0 && token.UserId != owner) || (!final && token.Status != common.TokenStatusEnabled) {
		return 0, ErrTokenInvalid
	}
	amount := requested
	if !token.UnlimitedQuota && (!final || !uncapped) {
		available, err := settlementAvailableQuota(tx, BatchUpdateTypeTokenQuota, t.id, token.RemainQuota, token.BatchReserved)
		if err != nil {
			return 0, err
		}
		room := max(int64(0), available+int64(min(max(overdraft, 0), common.MaxQuota)))
		if room < int64(amount) {
			if !final {
				return 0, nil
			}
			amount = int(room)
		}
	}
	if amount == 0 {
		return 0, nil
	}
	t.key, t.invalidate = token.Key, true
	update := tx.Model(&Token{}).Where("id = ?", t.id)
	if final {
		update = update.Unscoped()
	} else {
		update = update.Where("status = ?", common.TokenStatusEnabled)
	}
	res = update.Updates(map[string]any{
		"remain_quota":  gorm.Expr("remain_quota - ?", amount),
		"used_quota":    gorm.Expr("used_quota + ?", amount),
		"accessed_time": common.GetTimestamp(),
	})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected != 1 {
		return 0, ErrTokenInvalid
	}
	return amount, nil
}
