package model

import (
	"database/sql"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRound20AlipayCreditIsAtomic(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	require.NoError(t, populateUserBaseCache(u.ToBaseUser()))
	order := TopUp{UserId: u.Id, Amount: 2, Money: 14, TradeNo: "alipay-test", PaymentProvider: PaymentProviderAlipayF2F, PaymentMethod: PaymentMethodAlipayF2F, Status: common.TopUpStatusPending}
	require.NoError(t, DB.Create(&order).Error)
	require.Error(t, RechargeAlipayF2F(order.TradeNo, "13.99", ""))
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:fail_credit", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(sql.ErrConnDone)
		}
	}))
	require.Error(t, RechargeAlipayF2F(order.TradeNo, "14.00", ""))
	require.NoError(t, DB.Callback().Update().Remove("test:fail_credit"))
	require.NoError(t, DB.First(&order, order.Id).Error)
	assert.Equal(t, common.TopUpStatusPending, order.Status)
	assert.Zero(t, order.CompleteTime)
	require.NoError(t, RechargeAlipayF2F(order.TradeNo, "14.00", ""))
	require.NoError(t, RechargeAlipayF2F(order.TradeNo, "14", ""))
	got, err := GetUserQuota(u.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 1011000, got)
	require.NoError(t, DB.First(&order, order.Id).Error)
	assert.Equal(t, common.TopUpStatusSuccess, order.Status)

	order.Id, order.TradeNo, order.Status = 0, "alipay-overflow", common.TopUpStatusPending
	require.NoError(t, DB.Create(&order).Error)
	require.NoError(t, DB.Model(&u).Update("quota", common.MaxQuota-1).Error)
	require.ErrorIs(t, RechargeAlipayF2F(order.TradeNo, "14", ""), ErrTopUpQuotaLimitExceeded)
	require.NoError(t, DB.First(&order, order.Id).Error)
	assert.Equal(t, common.TopUpStatusPending, order.Status)
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.EqualValues(t, common.MaxQuota-1, u.Quota)
}

func TestRound20ReplayInvalidatesOnlyAfterCommit(t *testing.T) {
	server, u, token := setupQuotaCache(t)
	require.NoError(t, writeBatchJournal(getBatchJournalPath(), []batchFlushItem{
		{BatchId: "debit-wallet", Kind: batchItemKindUser, TargetId: u.Id, QuotaDelta: -8000},
		{BatchId: "debit-token", Kind: batchItemKindToken, TargetId: token.Id, QuotaDelta: -8000},
	}))
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:fail_replay", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" || tx.Statement.Table == "tokens" {
			tx.AddError(sql.ErrConnDone)
		}
	}))
	require.Error(t, RecoverBatchUpdateJournal())
	require.NoError(t, DB.Callback().Update().Remove("test:fail_replay"))
	require.NoError(t, flushDirtyRedisCacheWithErr())
	require.True(t, isUserRedisDirty(u.Id))
	require.True(t, isTokenRedisDirty(token.Id))
	var n int64
	require.NoError(t, DB.Model(&BatchDirtyCacheRecord{}).Where("target_id IN ?", []int{u.Id, token.Id}).Count(&n).Error)
	assert.EqualValues(t, 2, n)
	// A different node rebuilt its cache from SQL while the first write failed.
	server.HSet(getUserCacheKey(u.Id), "Quota", "11000")
	server.HSet("token:"+common.GenerateHMAC(token.Key), "RemainQuota", "11000")
	FlushBatchUpdate()
	assert.False(t, server.Exists(getUserCacheKey(u.Id)))
	assert.False(t, server.Exists("token:"+common.GenerateHMAC(token.Key)))
	assert.False(t, isUserRedisDirty(u.Id))
	assert.False(t, isTokenRedisDirty(token.Id))
	require.NoError(t, DB.First(&u, u.Id).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Equal(t, 3000, u.Quota)
	assert.Equal(t, 3000, token.RemainQuota)
}

func TestRound20ReplayAcrossSeparateOutages(t *testing.T) {
	server, user, _ := setupQuotaCache(t)
	key := getUserCacheKey(user.Id)
	require.NoError(t, writeBatchJournal(getBatchJournalPath(), []batchFlushItem{
		{BatchId: "first", Kind: batchItemKindUser, TargetId: user.Id, QuotaDelta: -2000},
		{BatchId: "second", Kind: batchItemKindUser, TargetId: user.Id, QuotaDelta: -3000},
	}))
	writes := 0
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:second_write", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			writes++
			if writes == 2 {
				tx.AddError(sql.ErrConnDone)
			}
		}
	}))
	require.Error(t, RecoverBatchUpdateJournal())
	require.NoError(t, DB.Callback().Update().Remove("test:second_write"))
	require.True(t, isUserRedisDirty(user.Id))
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.Equal(t, 9000, user.Quota)
	server.HSet(key, "Quota", "9000")
	server.SetError("ERR disconnected")
	FlushBatchUpdate()
	require.Zero(t, GetBatchUpdateHealth().PendingRecords)
	require.True(t, isUserRedisDirty(user.Id))
	got, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 6000, got)
	require.FileExists(t, getRedisDirtyJournalPath())
	ResetBatchUpdaterForTest()
	server.SetError("")
	require.NoError(t, RecoverDirtyRedisCache())
	assert.False(t, server.Exists(key))
	assert.False(t, isUserRedisDirty(user.Id))
	got, err = GetUserQuota(user.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 6000, got)
}

func TestRound20HardDeleteDuringCacheOutage(t *testing.T) {
	for _, recoverFrom := range []string{"file", "database"} {
		t.Run(recoverFrom, func(t *testing.T) {
			server, u, token := setupQuotaCache(t)
			require.NoError(t, DB.AutoMigrate(&TwoFABackupCode{}, &TwoFA{}, &PasskeyCredential{}, &UserOAuthBinding{}))
			require.NoError(t, cacheSetToken(token))
			key := "token:" + common.GenerateHMAC(token.Key)
			server.SetError("ERR offline")
			require.NoError(t, u.HardDelete())
			server.SetError("")
			require.True(t, server.Exists(key))
			data, err := os.ReadFile(getRedisDirtyJournalPath())
			require.NoError(t, err)
			assert.NotContains(t, string(data), token.Key)
			assert.Contains(t, string(data), key)
			var mirror BatchDirtyCacheRecord
			require.NoError(t, DB.Where("kind = ? AND target_id = ?", batchItemKindToken, token.Id).First(&mirror).Error)
			assert.Equal(t, key, mirror.CacheKey)
			if recoverFrom == "file" {
				require.NoError(t, DB.Delete(&mirror).Error)
			} else {
				require.NoError(t, os.Remove(getRedisDirtyJournalPath()))
			}
			ResetBatchUpdaterForTest()
			require.NoError(t, RecoverDirtyRedisCache())
			assert.False(t, server.Exists(key))
			assert.False(t, isTokenRedisDirty(token.Id))
			var count int64
			require.NoError(t, DB.Model(&BatchDirtyCacheRecord{}).Where("kind = ? AND target_id = ?", batchItemKindToken, token.Id).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestRound20QualificationCountsExternalPurchasesOnce(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	require.NoError(t, DB.Create(&TopUp{UserId: u.Id, TradeNo: "small", Amount: 1000, PaymentProvider: PaymentProviderCreem, Status: common.TopUpStatusSuccess}).Error)
	got, err := getQualificationAmount(DB, u.Id)
	require.NoError(t, err)
	assert.InDelta(t, 0.002, got, 1e-9)
	order := SubscriptionOrder{UserId: u.Id, TradeNo: "external", Money: 50, Status: common.TopUpStatusSuccess, PaymentProvider: PaymentProviderStripe, PaymentMethod: PaymentMethodStripe}
	require.NoError(t, DB.Create(&order).Error)
	require.NoError(t, upsertSubscriptionTopUpTx(DB, &order))
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: u.Id, TradeNo: "wallet", Money: 100, Status: common.TopUpStatusSuccess, PaymentMethod: PaymentMethodBalance}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: u.Id, TradeNo: "pending", Money: 100, Status: common.TopUpStatusPending, PaymentProvider: PaymentProviderStripe}).Error)
	got, err = getQualificationAmount(DB, u.Id)
	require.NoError(t, err)
	assert.InDelta(t, 50.002, got, 1e-9)
}
