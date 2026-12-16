package model

import (
	"errors"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRecoveryInviteDoesNotPostFrozenQuota(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	old := common.QuotaForInviter
	common.QuotaForInviter = 250
	t.Cleanup(func() { common.QuotaForInviter = old })
	require.NoError(t, DB.Model(&u).Update("quota", 10000).Error)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, inviteUser(u.Id))
	}
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 10000, u.Quota)
	assert.EqualValues(t, 8000, u.BatchReserved)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 2000, u.Quota)
	assert.Equal(t, 2, u.AffCount)
	assert.Equal(t, 500, u.AffQuota)
	assert.Equal(t, 500, u.AffHistoryQuota)
}

func TestRecoveryRejectedHoldOnLostConfirmation(t *testing.T) {
	for _, mode := range []string{"restart", "peer_expiry", "online"} {
		t.Run(mode, func(t *testing.T) {
			_, u, tk := setupQuotaCache(t)
			require.NoError(t, ensureBatchIdempotencyReady(DB))
			sqlDB, err := DB.DB()
			require.NoError(t, err)
			original := DB
			func() {
				DB = original.Session(&gorm.Session{NewDB: true, Context: t.Context()})
				DB.Statement.ConnPool = &ledgerLostReplyPool{sqlDB}
				defer func() { DB = original }()
				require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:no_hold_reply", func(tx *gorm.DB) {
					if tx.Statement.Table == "batch_quota_holds" || tx.Statement.Table == "batch_update_records" {
						tx.AddError(errors.New("confirmation unavailable"))
					}
				}))
				defer DB.Callback().Query().Remove("test:no_hold_reply")
				_, err = PreConsumeUserQuota(u.Id, 8000)
				require.ErrorContains(t, err, "unconfirmed shared quota")
				_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
				require.ErrorContains(t, err, "unconfirmed shared quota")
			}()
			require.NoError(t, DB.First(&u, u.Id).Error)
			require.NoError(t, DB.First(&tk, tk.Id).Error)
			require.EqualValues(t, 8000, u.BatchReserved)
			require.EqualValues(t, 8000, tk.BatchReserved)
			switch mode {
			case "peer_expiry":
				require.NoError(t, settleExpiredQuotaHolds(common.GetTimestamp()+86400))
			case "online":
				FlushBatchUpdate()
			case "restart":
				ResetBatchUpdaterForTest()
				require.NoError(t, RecoverBatchUpdateJournal())
			}
			for range 2 {
				require.NoError(t, DB.First(&u, u.Id).Error)
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Zero(t, u.BatchReserved)
				assert.Zero(t, tk.BatchReserved)
				assert.Equal(t, 11000, u.Quota)
				assert.Equal(t, 11000, tk.RemainQuota)
				assert.Zero(t, tk.UsedQuota)
				ResetBatchUpdaterForTest()
				require.NoError(t, RecoverBatchUpdateJournal())
			}
		})
	}
}

func TestRecoveryApprovalResponseLost(t *testing.T) {
	for _, mode := range []string{"online", "restart", "peer_expiry"} {
		t.Run(mode, func(t *testing.T) {
			_, u, _ := setupQuotaCache(t)
			require.NoError(t, ensureBatchIdempotencyReady(DB))
			func() {
				require.NoError(t, DB.Callback().Update().After("gorm:update").Register("test:lost_approval", func(tx *gorm.DB) {
					if tx.Statement.Table == "batch_quota_holds" {
						tx.AddError(errors.New("lost admission reply"))
					}
				}))
				defer DB.Callback().Update().Remove("test:lost_approval")
				require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:no_approval_reply", func(tx *gorm.DB) {
					if tx.Statement.Table == "batch_quota_holds" {
						tx.AddError(errors.New("confirmation unavailable"))
					}
				}))
				defer DB.Callback().Query().Remove("test:no_approval_reply")
				_, err := PreConsumeUserQuota(u.Id, 8000)
				require.ErrorContains(t, err, "unconfirmed shared quota admission")
			}()
			if mode == "peer_expiry" {
				require.NoError(t, settleExpiredQuotaHolds(common.GetTimestamp()+86400))
			}
			if mode != "online" {
				ResetBatchUpdaterForTest()
				require.NoError(t, RecoverBatchUpdateJournal())
			}
			for range 2 {
				FlushBatchUpdate()
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Equal(t, 11000, u.Quota)
				assert.Zero(t, u.BatchReserved)
				assert.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
			}
		})
	}
}

func TestRecoveryPrivateLists(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	common.RedisEnabled = false
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	for range 2 {
		got, err := GetUserById(u.Id, false)
		require.NoError(t, err)
		assert.Equal(t, 3000, got.Quota)
		users, _, err := GetAllUsers(&common.PageInfo{Page: 1, PageSize: 10})
		require.NoError(t, err)
		require.Len(t, users, 1)
		assert.Equal(t, 3000, users[0].Quota)
		users, _, err = SearchUsers(u.Username, "", nil, nil, 0, 10)
		require.NoError(t, err)
		require.Len(t, users, 1)
		assert.Equal(t, 3000, users[0].Quota)
		list, err := GetAllUserTokens(u.Id, 0, 10)
		require.NoError(t, err)
		require.Len(t, list, 1)
		found, _, err := SearchUserTokens(u.Id, "", "", 0, 10)
		require.NoError(t, err)
		require.Len(t, found, 1)
		for _, item := range []*Token{list[0], found[0]} {
			assert.Equal(t, 3000, item.RemainQuota)
			assert.Equal(t, 8000, item.UsedQuota)
		}
		FlushBatchUpdate()
	}
}

func TestRecoveryEditTokenWithPeerHold(t *testing.T) {
	_, _, tk := setupQuotaCache(t)
	_, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	ResetBatchUpdaterForTest()
	current, _, _, err := readConsistentTokenSnapshot(tk.Id)
	require.NoError(t, err)
	stale := current
	limit := 50000
	require.NoError(t, current.UpdateWithQuota(&limit))
	assert.Equal(t, limit, current.RemainQuota)
	assert.Equal(t, 8000, current.UsedQuota)
	require.ErrorIs(t, stale.UpdateWithQuota(&limit), ErrTokenQuotaChanged)
	require.NoError(t, RecoverBatchUpdateJournal())
	require.NoError(t, DB.First(&tk, tk.Id).Error)
	assert.Equal(t, limit, tk.RemainQuota)
	assert.Equal(t, 8000, tk.UsedQuota)
	assert.Zero(t, tk.BatchReserved)
}

func TestRecoveryCreditCache(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	old := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = old })
	require.NoError(t, DB.Model(&u).Update("aff_quota", 500000).Error)
	_, err := PreConsumeUserQuota(u.Id, 9000)
	require.NoError(t, err)
	for _, tc := range []struct {
		method string
		want   int
	}{{"affiliate", 502000}, {"code", 602000}, {"stripe", 1102000}} {
		before, err := GetUserCache(u.Id)
		require.NoError(t, err)
		switch tc.method {
		case "affiliate":
			require.NoError(t, u.TransferAffQuotaToQuota(500000))
		case "code":
			code := Redemption{Key: "redeem-credit", Status: common.RedemptionCodeStatusEnabled, Quota: 100000}
			require.NoError(t, DB.Create(&code).Error)
			_, err = Redeem(code.Key, u.Id)
			require.NoError(t, err)
		case "stripe":
			up := TopUp{UserId: u.Id, TradeNo: "recovery-test", PaymentProvider: PaymentProviderStripe, Money: 1, Status: common.TopUpStatusPending}
			require.NoError(t, DB.Create(&up).Error)
			require.NoError(t, Recharge(up.TradeNo, "customer-test", ""))
		}
		assert.Less(t, before.Quota, tc.want)
		got, err := GetUserQuota(u.Id, false)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got, tc.method)
		after, err := GetUserCache(u.Id)
		require.NoError(t, err)
		assert.Equal(t, tc.want, after.Quota, tc.method)
	}
	_, err = PreConsumeUserQuota(u.Id, 1102000)
	require.NoError(t, err)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Zero(t, u.Quota)
}

func TestRecoveryUsageInvalidOwnerAndOnlineRetry(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	common.BatchUpdateEnabled = false
	ch := Channel{Id: 951, Name: "test", Key: "local"}
	require.NoError(t, DB.Create(&ch).Error)
	errDB := errors.New("usage unavailable")
	RecordSettlementUsage(0, 0, 0, 0, errDB)
	require.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:missing_usage", func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" || tx.Statement.Table == "users" {
			tx.AddError(errDB)
		}
	}))
	RecordSettlementUsage(0, ch.Id, 300, 500, errDB)
	RecordSettlementUsage(u.Id, 0, 300, 500, errDB)
	require.NoError(t, DB.Callback().Update().Remove("test:missing_usage"))
	require.Len(t, discoverBatchJournalFiles(getBatchJournalPath()), 2)
	for range 2 {
		FlushBatchUpdate()
		require.NoError(t, DB.First(&ch, ch.Id).Error)
		require.NoError(t, DB.First(&u, u.Id).Error)
		assert.EqualValues(t, 500, ch.UsedQuota)
		assert.Equal(t, 300, u.UsedQuota)
		assert.Equal(t, 1, u.RequestCount)
		assert.False(t, GetBatchUpdateHealth().JournalCorrupt)
		assert.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
	}
}

func TestRecoveryRefundOnlineWithoutRestart(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint(shared), func(t *testing.T) {
			_, u, tk := setupQuotaCache(t)
			common.BatchUpdateEnabled = shared
			_, err := PreConsumeUserQuota(u.Id, 8000)
			require.NoError(t, err)
			_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
			require.NoError(t, err)
			refund := NewQuotaRefund(u.Id, 8000, tk.Id, tk.Key, 8000)
			require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:defer_refund", func(tx *gorm.DB) {
				if tx.Statement.Table == "tokens" {
					tx.AddError(errors.New("temporary outage"))
				}
			}))
			err = refund.Apply()
			require.NoError(t, DB.Callback().Update().Remove("test:defer_refund"))
			require.Error(t, err)
			q, err := GetUserQuota(u.Id, true)
			require.NoError(t, err)
			require.Equal(t, 3000, q)
			for range 2 {
				FlushBatchUpdate()
				require.NoError(t, DB.First(&u, u.Id).Error)
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Equal(t, 11000, u.Quota)
				assert.Equal(t, 11000, tk.RemainQuota)
				assert.Zero(t, tk.UsedQuota)
				q, err := GetUserQuota(u.Id, false)
				require.NoError(t, err)
				assert.Equal(t, 11000, q)
				assert.False(t, GetBatchUpdateHealth().JournalPersisted)
				require.NoError(t, refund.Apply())
			}
		})
	}
}
