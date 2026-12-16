package model

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// SubscriptionStreamDebit contains cumulative amounts for a single request.
// The subscription never borrows from the wallet or its overdraft allowance.
type SubscriptionStreamDebit struct {
	SubscriptionID int
	Reserved       int
	TokenID        int
	TokenKey       string
	TokenReserved  int
	Playground     bool
	MaxOverdraft   int
	UncappedToken  bool
}

// Charge reserves the full target or nothing. Only final settlement may take
// less, and both ledgers are then increased to the same affordable target.
func (d SubscriptionStreamDebit) Charge(target int, final bool) (int, error) {
	if d.SubscriptionID <= 0 || target < 0 || target > common.MaxQuota || d.Reserved < 0 || d.TokenReserved < 0 || (!d.Playground && d.TokenID <= 0) {
		return 0, errors.New("invalid subscription stream charge")
	}
	charged := target
	var key *settlementToken
	if !d.Playground {
		key = &settlementToken{id: d.TokenID, key: d.TokenKey}
	}
	err := key.run(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).First(&sub, d.SubscriptionID).Error; err != nil {
			return err
		}
		if !final && (sub.Status != "active" || (sub.EndTime > 0 && sub.EndTime <= getDBTimestamp(tx))) {
			charged = 0
			return nil
		}
		if sub.AmountUsed < 0 || sub.AmountTotal < 0 {
			return errors.New("invalid subscription balance")
		}
		if sub.AmountTotal > 0 {
			remaining := max(int64(0), sub.AmountTotal-sub.AmountUsed)
			if remaining < int64(charged-d.Reserved) {
				charged = d.Reserved + int(remaining)
			}
		}
		if !final && charged < target {
			return nil
		}
		if key != nil && charged > d.TokenReserved {
			delta, err := key.debit(tx, sub.UserId, charged-d.TokenReserved, d.MaxOverdraft, final, d.UncappedToken)
			if err == nil {
				charged = d.TokenReserved + delta
			} else if !errors.Is(err, ErrSettlementTokenMissing) {
				return err
			}
		}
		if !final && charged < target {
			return nil
		}
		delta := charged - d.Reserved
		if delta <= 0 {
			return nil
		}
		if sub.AmountUsed > math.MaxInt64-int64(delta) {
			return errors.New("subscription usage overflow")
		}
		res := tx.Model(&sub).Update("amount_used", sub.AmountUsed+int64(delta))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errBatchTargetNotFound
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if !final && charged < target {
		return 0, nil
	}
	return charged, nil
}
