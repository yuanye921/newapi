package model

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestStreamPlanCancellationAfterCleanup(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		removeMarker, removeSub bool
	}{
		{"pending", false, false}, {"old cleanup", true, false}, {"removed subscription", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, u, tk := setupQuotaCache(t)
			common.BatchUpdateEnabled = false
			require.NoError(t, DB.AutoMigrate(&UserSubscription{}, &SubscriptionPreConsumeRecord{}))
			sub := UserSubscription{UserId: u.Id, AmountUsed: 30000, AmountTotal: 50000, Status: "active"}
			require.NoError(t, DB.Create(&sub).Error)
			record := SubscriptionPreConsumeRecord{UserId: u.Id, UserSubscriptionId: sub.Id, RequestId: common.GetUUID(), Status: "consumed", PreConsumed: 10000}
			require.NoError(t, DB.Create(&record).Error)
			_, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 10000, false)
			require.NoError(t, err)
			refund := NewSubscriptionCancellation(record.RequestId, sub.Id, 10000, 0, tk.Id, tk.Key, 10000)
			require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:subscription_cancel_pending", func(tx *gorm.DB) {
				if tx.Statement.Table == "tokens" {
					tx.AddError(errors.New("token temporarily offline"))
				}
			}))
			err = refund.Apply()
			require.NoError(t, DB.Callback().Update().Remove("test:subscription_cancel_pending"))
			require.Error(t, err)
			old := SubscriptionPreConsumeRecord{UserId: u.Id, UserSubscriptionId: sub.Id, RequestId: common.GetUUID(), Status: "refunded", PreConsumed: 10000}
			require.NoError(t, DB.Create(&old).Error)
			require.NoError(t, DB.Model(&SubscriptionPreConsumeRecord{}).Where("id IN ?", []int{old.Id, record.Id}).UpdateColumn("updated_at", GetDBTimestamp()-40*86400).Error)
			_, err = CleanupSubscriptionPreConsumeRecords(0)
			require.NoError(t, err)
			var count int64
			require.NoError(t, DB.Model(&SubscriptionPreConsumeRecord{}).Where("id = ?", old.Id).Count(&count).Error)
			assert.Zero(t, count)
			if tc.removeMarker {
				require.NoError(t, DB.Delete(&record).Error)
				require.ErrorIs(t, RefundSubscriptionPreConsume(record.RequestId), gorm.ErrRecordNotFound)
			} else {
				require.NoError(t, DB.First(&record, record.Id).Error)
			}
			if tc.removeSub {
				require.NoError(t, DB.Unscoped().Delete(&sub).Error)
			}
			ResetBatchUpdaterForTest()
			require.NoError(t, RecoverBatchUpdateJournal())
			require.NoError(t, refund.Apply())
			require.NoError(t, NewSubscriptionCancellation(record.RequestId, sub.Id, 10000, 0, tk.Id, tk.Key, 10000).Apply())
			FlushBatchUpdate()
			assert.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
			assert.False(t, GetBatchUpdateHealth().HasError)
			require.NoError(t, DB.First(&tk, tk.Id).Error)
			assert.Equal(t, 11000, tk.RemainQuota)
			assert.Zero(t, tk.UsedQuota)
			if !tc.removeSub {
				require.NoError(t, DB.First(&sub, sub.Id).Error)
				assert.EqualValues(t, 20000, sub.AmountUsed)
			}
		})
	}
}

func TestStreamPlanConcurrentReservations(t *testing.T) {
	server, u, tk := setupQuotaCache(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}))
	sub := UserSubscription{UserId: u.Id, AmountTotal: 15000, AmountUsed: 4000, Status: "active"}
	require.NoError(t, DB.Create(&sub).Error)
	other := Token{UserId: u.Id, Key: "other-sub-stream", RemainQuota: 11000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, DB.Create(&other).Error)
	for _, key := range []Token{tk, other} {
		_, err := PreConsumeTokenRemainQuota(key.Id, key.Key, 2000, false)
		require.NoError(t, err)
	}
	server.SetError("ERR temporarily offline")
	type result struct {
		d      SubscriptionStreamDebit
		amount int
		err    error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, key := range []Token{tk, other} {
		go func() {
			d := SubscriptionStreamDebit{SubscriptionID: sub.Id, TokenID: key.Id, Reserved: 2000, TokenReserved: 2000}
			<-start
			amount, err := d.Charge(10000, false)
			results <- result{d, amount, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	if first.amount == 0 {
		first, second = second, first
	}
	require.Equal(t, 10000, first.amount)
	require.Zero(t, second.amount)
	final, err := second.d.Charge(10000, true)
	require.NoError(t, err)
	assert.Equal(t, 5000, final)
	server.SetError("")
	FlushBatchUpdate()
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 15000, sub.AmountUsed)
	for _, r := range []result{first, second} {
		key := tk.Key
		if r.d.TokenID == other.Id {
			key = other.Key
		}
		token, err := GetTokenByKey(key, false)
		require.NoError(t, err)
		want := r.amount
		if want == 0 {
			want = 5000
		}
		assert.Equal(t, want, token.UsedQuota)
		assert.Equal(t, 11000-want, token.RemainQuota)
	}
}

func TestStreamPlanSharedTokenHold(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}))
	sub := UserSubscription{UserId: u.Id, AmountTotal: 50000, AmountUsed: 2000, Status: "active"}
	require.NoError(t, DB.Create(&sub).Error)
	_, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	d := SubscriptionStreamDebit{SubscriptionID: sub.Id, TokenID: tk.Id, Reserved: 2000, TokenReserved: 2000, MaxOverdraft: 1000}
	charged, err := d.Charge(10000, false)
	require.NoError(t, err)
	assert.Zero(t, charged)
	charged, err = d.Charge(10000, true)
	require.NoError(t, err)
	assert.Equal(t, 6000, charged)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&tk, tk.Id).Error)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 6000, sub.AmountUsed)
	assert.Equal(t, -1000, tk.RemainQuota)
	assert.Equal(t, 12000, tk.UsedQuota)
}
