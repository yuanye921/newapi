package service

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLowQuotaLimitSurvivesRedisTransition(t *testing.T) {
	server := miniredis.RunT(t)
	original, enabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = original, enabled; require.NoError(t, client.Close()) })
	for _, offlineFirst := range []bool{false, true} {
		if offlineFirst {
			server.SetError("ERR offline")
		}
		release, ok := acquireSingleInFlightSlot("quota-limit-transition", 1)
		require.True(t, ok)
		if offlineFirst {
			server.SetError("")
		} else {
			server.SetError("ERR offline")
		}
		extra, ok := acquireSingleInFlightSlot("quota-limit-transition", 1)
		assert.False(t, ok)
		server.SetError("")
		if extra != nil {
			extra()
		}
		release()
	}
}

func TestRefundAndLateSettlementAreMutuallyExclusive(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.trust_quota": "0"})
	oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	t.Cleanup(func() { common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch })
	db := model.DB
	require.NoError(t, db.Exec("DELETE FROM users").Error)
	require.NoError(t, db.Exec("DELETE FROM tokens").Error)
	u := model.User{Id: 904, Username: "refund", Quota: 10000, AffCode: "u904"}
	tk := model.Token{Id: 905, UserId: u.Id, Key: "refund-905", Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Create(&tk).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: tk.Id, TokenKey: tk.Key, ChannelMeta: &relaycommon.ChannelMeta{}}
	info.UserSetting.BillingPreference = "wallet_only"
	require.Nil(t, PreConsumeBilling(ctx, 6000, info))
	info.Billing.Refund(ctx)
	require.True(t, common.WaitAsyncRefunds(5*time.Second))
	require.NoError(t, info.Billing.Settle(0))
	require.NoError(t, db.First(&u, u.Id).Error)
	require.NoError(t, db.First(&tk, tk.Id).Error)
	assert.Equal(t, 10000, u.Quota)
	assert.Equal(t, 10000, tk.RemainQuota)
	assert.Zero(t, tk.UsedQuota)
}

func TestPartialSettlementRejectsFurtherReserves(t *testing.T) {
	oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	t.Cleanup(func() { common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch })
	db := model.DB
	require.NoError(t, db.Exec("DELETE FROM users").Error)
	require.NoError(t, db.Exec("DELETE FROM tokens").Error)
	u := model.User{Id: 906, Username: "partial", Quota: 10000, AffCode: "u906"}
	tk := model.Token{Id: 907, UserId: u.Id, Key: "partial-907", Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Create(&tk).Error)
	info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: tk.Id, TokenKey: tk.Key, ChannelMeta: &relaycommon.ChannelMeta{}}
	session := &BillingSession{relayInfo: info, funding: &WalletFunding{userId: u.Id}}
	require.NoError(t, db.Callback().Update().Before("gorm:begin_transaction").Register("test:token_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			tx.AddError(errors.New("temporary failure"))
		}
	}))
	err := session.Settle(2500)
	require.NoError(t, db.Callback().Update().Remove("test:token_failure"))
	require.Error(t, err)
	ok, _ := session.ReserveStreamQuota(4000, 0)
	assert.False(t, ok)
	require.NoError(t, session.Settle(2500))
	require.NoError(t, db.First(&u, u.Id).Error)
	require.NoError(t, db.First(&tk, tk.Id).Error)
	assert.Equal(t, 7500, u.Quota)
	assert.Equal(t, 7500, tk.RemainQuota)
}

func TestShortHighCostStreamDeltaRequiresReservation(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.enable_stream_quota_cutoff": "true", "quota_setting.max_overdraft_quota": "0"})
	info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{}, UserId: 908, IsPlayground: false, TokenUnlimited: true, OriginModelName: "short-high-cost", PriceData: types.PriceData{ModelRatio: 10000, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	require.NoError(t, model.DB.Exec("DELETE FROM users WHERE id = ?", info.UserId).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: info.UserId, Username: "tiny", AffCode: "tiny908", Quota: 1}).Error)
	info.Billing = &BillingSession{relayInfo: info, funding: &WalletFunding{userId: info.UserId}}
	guard := NewStreamQuotaGuard(info)
	require.NotNil(t, guard)
	allowed, _, _ := guard.InspectFrame(`{"type":"response.output_text.delta","delta":"costly"}`)
	assert.False(t, allowed)
}

func TestWalletRefundSurvivesTokenWriteOutage(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.trust_quota": "0"})
	t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "recovery.json"))
	oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	model.ResetBatchUpdaterForTest()
	t.Cleanup(func() {
		model.ResetBatchUpdaterForTest()
		common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch
	})
	db := model.DB
	require.NoError(t, db.Exec("DELETE FROM users").Error)
	require.NoError(t, db.Exec("DELETE FROM tokens").Error)
	u := model.User{Id: 909, Username: "refund-recovery", Quota: 10000, AffCode: "u909"}
	tk := model.Token{Id: 910, UserId: u.Id, Key: "refund-910", Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Create(&tk).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: tk.Id, TokenKey: tk.Key, ChannelMeta: &relaycommon.ChannelMeta{}}
	info.UserSetting.BillingPreference = "wallet_only"
	require.Nil(t, PreConsumeBilling(ctx, 6000, info))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:token_refund_outage", func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			tx.AddError(errors.New("temporary token outage"))
		}
	}))
	info.Billing.Refund(ctx)
	info.Billing.Refund(ctx)
	require.True(t, common.WaitAsyncRefunds(5*time.Second))
	require.NoError(t, db.Callback().Update().Remove("test:token_refund_outage"))
	require.NoError(t, db.First(&u, u.Id).Error)
	require.NoError(t, db.First(&tk, tk.Id).Error)
	assert.Equal(t, u.Quota, tk.RemainQuota)
	for range 2 {
		model.ResetBatchUpdaterForTest()
		require.NoError(t, model.RecoverBatchUpdateJournal())
		require.NoError(t, db.First(&u, u.Id).Error)
		require.NoError(t, db.First(&tk, tk.Id).Error)
		assert.Equal(t, 10000, u.Quota)
		assert.Equal(t, 10000, tk.RemainQuota)
		assert.Zero(t, tk.UsedQuota)
	}
}

func TestFailedZeroUsageSettleRemainsRefundable(t *testing.T) {
	for _, failedTable := range []string{"users", "tokens"} {
		t.Run(failedTable, func(t *testing.T) {
			saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.trust_quota": "0"})
			t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "zero_settle_refund.json"))
			oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
			common.RedisEnabled, common.BatchUpdateEnabled = false, false
			model.ResetBatchUpdaterForTest()
			t.Cleanup(func() {
				model.ResetBatchUpdaterForTest()
				common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch
			})

			db := model.DB
			require.NoError(t, db.Exec("DELETE FROM users").Error)
			require.NoError(t, db.Exec("DELETE FROM tokens").Error)
			u := model.User{Id: 911, Username: "zero-settle", Quota: 10000, AffCode: "u911", Status: common.UserStatusEnabled}
			tk := model.Token{Id: 912, UserId: u.Id, Key: "zero-settle-912", Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1}
			require.NoError(t, db.Create(&u).Error)
			require.NoError(t, db.Create(&tk).Error)

			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{
				UserId:          u.Id,
				TokenId:         tk.Id,
				TokenKey:        tk.Key,
				OriginModelName: "gpt-4o",
				ChannelMeta:     &relaycommon.ChannelMeta{},
				PriceData:       types.PriceData{ModelRatio: 1, CompletionRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, PreConsumeBilling(ctx, 6000, info))

			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:zero_settle_outage", func(tx *gorm.DB) {
				if tx.Statement.Table == failedTable {
					tx.AddError(errors.New("transient user db outage"))
				}
			}))
			PostTextConsumeQuota(ctx, info, &dto.Usage{}, nil)
			require.NoError(t, db.Callback().Update().Remove("test:zero_settle_outage"))

			// Both credits are atomic now. Regardless of the failed table the
			// original refund remains retryable, with the same receipt IDs.
			assert.True(t, info.Billing.NeedsRefund())
			FinishZeroUsageRefund(ctx, info)
			require.False(t, info.Billing.NeedsRefund())
			assert.False(t, claimUsageReport(info), "a second final bill must not reopen a completed zero-usage refund")
			require.NoError(t, db.First(&u, u.Id).Error)
			require.Equal(t, 10000, u.Quota)
			FinishZeroUsageRefund(ctx, info)
			info.Billing.Refund(ctx)
			require.True(t, common.WaitAsyncRefunds(5*time.Second))

			require.NoError(t, db.First(&u, u.Id).Error)
			require.NoError(t, db.First(&tk, tk.Id).Error)
			assert.Equal(t, 10000, u.Quota)
			assert.Equal(t, 10000, tk.RemainQuota)
			assert.Zero(t, tk.UsedQuota)
		})
	}
}

func TestLedgerInterimUsageBlocksNextOutput(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.enable_stream_quota_cutoff": "true", "quota_setting.max_overdraft_quota": "25000"})
	require.NoError(t, model.DB.Exec("DELETE FROM users WHERE id = ?", 918).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 918, Username: "interim918", AffCode: "i918", Quota: 0}).Error)
	for _, report := range []string{`{"usage":{"completion_tokens":1000},"choices":[]}`, `{"type":"message_delta","delta":{"stop_reason":null},"usage":{"output_tokens":1000}}`} {
		info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{}, UserId: 918, TokenUnlimited: true, OriginModelName: "local", PriceData: types.PriceData{ModelRatio: 1, CompletionRatio: 50, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
		info.SetEstimatePromptTokens(100)
		info.FinalPreConsumedQuota = 15000
		guard := NewStreamQuotaGuard(info)
		require.NotNil(t, guard)
		ok, bill, _ := guard.InspectFrame(report)
		require.False(t, ok)
		assert.Contains(t, bill, "1000")
		ok, _, _ = guard.InspectFrame(`{"choices":[{"delta":{"content":"extra"}}]}`)
		assert.False(t, ok)
		assert.Equal(t, 50100, guard.EstimatedQuota())
	}
}

func TestLedgerSettlementRefundRecovery(t *testing.T) {
	for _, tc := range []struct {
		name        string
		pre, actual int
		transient   bool
	}{
		{"outage", 10000, 2000, false}, {"zero usage retry", 6000, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.trust_quota": "0"})
			dir := t.TempDir()
			t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(dir, "refund.json"))
			redis, batch := common.RedisEnabled, common.BatchUpdateEnabled
			common.RedisEnabled, common.BatchUpdateEnabled = false, false
			model.ResetBatchUpdaterForTest()
			t.Cleanup(func() {
				model.ResetBatchUpdaterForTest()
				common.RedisEnabled, common.BatchUpdateEnabled = redis, batch
			})
			db := model.DB
			require.NoError(t, db.Exec("DELETE FROM users").Error)
			require.NoError(t, db.Exec("DELETE FROM tokens").Error)
			ch := model.Channel{Id: 923, Name: "settlement usage", Key: "test"}
			require.NoError(t, db.Exec("DELETE FROM channels WHERE id = ?", ch.Id).Error)
			require.NoError(t, db.Create(&ch).Error)
			u := model.User{Id: 921, Username: "ledger", AffCode: "l921", Status: common.UserStatusEnabled, Quota: 10000}
			tk := model.Token{Id: 922, UserId: u.Id, Key: "settlement-922", Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1}
			require.NoError(t, db.Create(&u).Error)
			require.NoError(t, db.Create(&tk).Error)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: tk.Id, TokenKey: tk.Key, OriginModelName: "local", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: ch.Id}, PriceData: types.PriceData{ModelRatio: 1, CompletionRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, PreConsumeBilling(ctx, tc.pre, info))
			attempts := 0
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:refund_db", func(tx *gorm.DB) {
				if tx.Statement.Table == "users" {
					attempts++
					if !tc.transient || attempts == 1 {
						tx.AddError(errors.New("refund temporarily unavailable"))
					}
				}
			}))
			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: tc.actual, TotalTokens: tc.actual}, nil)
			require.NoError(t, db.Callback().Update().Remove("test:refund_db"))
			require.Positive(t, attempts)
			if tc.transient {
				var row model.Log
				require.NoError(t, model.LOG_DB.Where("user_id = ?", u.Id).Last(&row).Error)
				assert.NotContains(t, row.Other, "settlement_error")
				assert.NotContains(t, row.Other, "pending_refund_quota")
				assert.False(t, info.Billing.NeedsRefund())
			} else {
				files, err := filepath.Glob(filepath.Join(dir, "*.pending.refund-*"))
				require.NoError(t, err)
				require.Len(t, files, 1)
			}
			for range 2 {
				model.ResetBatchUpdaterForTest()
				require.NoError(t, model.RecoverBatchUpdateJournal())
				require.NoError(t, db.First(&u, u.Id).Error)
				require.NoError(t, db.First(&tk, tk.Id).Error)
				assert.Equal(t, 10000-tc.actual, u.Quota)
				assert.Equal(t, tc.actual, u.UsedQuota)
				require.NoError(t, db.First(&ch, ch.Id).Error)
				assert.EqualValues(t, tc.actual, ch.UsedQuota)
				if tc.actual > 0 {
					assert.Equal(t, 1, u.RequestCount)
				}
				assert.Equal(t, 10000-tc.actual, tk.RemainQuota)
				assert.Equal(t, tc.actual, tk.UsedQuota)
				require.NoError(t, info.Billing.Settle(tc.actual))
			}
		})
	}
}

func TestRecoverySubscriptionRefund(t *testing.T) {
	for _, mode := range []string{"transient", "online", "restart", "token_outage_during_restart"} {
		t.Run(mode, func(t *testing.T) {
			truncate(t)
			t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "subscriptions.json"))
			model.ResetBatchUpdaterForTest()
			t.Cleanup(model.ResetBatchUpdaterForTest)
			oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
			common.RedisEnabled, common.BatchUpdateEnabled = false, false
			t.Cleanup(func() { common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch })
			db := model.DB
			sub := model.UserSubscription{Id: 961, UserId: 960, AmountTotal: 60000, AmountUsed: 15000, Status: "active"}
			tk := model.Token{Id: 962, UserId: sub.UserId, Key: "subscription-retry", RemainQuota: 30000, UsedQuota: 15000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
			require.NoError(t, db.Create(&sub).Error)
			require.NoError(t, db.Create(&tk).Error)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{UserId: sub.UserId, TokenId: tk.Id, TokenKey: tk.Key, BillingSource: BillingSourceSubscription, SubscriptionId: sub.Id, SubscriptionPreConsumed: 10000}
			session := &BillingSession{funding: &SubscriptionFunding{subscriptionId: sub.Id, preConsumed: 8000, extraConsumed: 2000}, relayInfo: info, tokenConsumed: 10000, preConsumedQuota: 10000}
			info.Billing = session
			attempts := 0
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:subscription_refund_outage", func(tx *gorm.DB) {
				if tx.Statement.Table == "user_subscriptions" {
					attempts++
					if mode != "transient" || attempts == 1 {
						tx.AddError(errors.New("offline"))
					}
				}
			}))
			err := SettleBilling(ctx, info, 2000)
			require.NoError(t, db.Callback().Update().Remove("test:subscription_refund_outage"))
			if mode == "transient" {
				require.NoError(t, err)
				assert.EqualValues(t, -8000, info.SubscriptionPostDelta)
				require.NoError(t, db.First(&sub, sub.Id).Error)
				require.EqualValues(t, 7000, sub.AmountUsed)
				require.False(t, session.NeedsRefund())
				model.FlushBatchUpdate()
			} else {
				require.Error(t, err)
				require.NoError(t, db.First(&tk, tk.Id).Error)
				assert.Equal(t, 30000, tk.RemainQuota)
				require.True(t, model.GetBatchUpdateHealth().JournalPersisted)
				if mode == "token_outage_during_restart" {
					model.ResetBatchUpdaterForTest()
					require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:subscription_token_outage", func(tx *gorm.DB) {
						if tx.Statement.Table == "tokens" {
							tx.AddError(errors.New("token refund unavailable"))
						}
					}))
					recoverErr := model.RecoverBatchUpdateJournal()
					require.NoError(t, db.Callback().Update().Remove("test:subscription_token_outage"))
					require.Error(t, recoverErr)
					require.NoError(t, db.First(&sub, sub.Id).Error)
					require.EqualValues(t, 15000, sub.AmountUsed)
					model.FlushBatchUpdate()
				} else if mode == "restart" {
					model.ResetBatchUpdaterForTest()
					require.NoError(t, model.RecoverBatchUpdateJournal())
				} else {
					model.FlushBatchUpdate()
				}
			}
			for range 2 {
				require.NoError(t, db.First(&sub, sub.Id).Error)
				require.NoError(t, db.First(&tk, tk.Id).Error)
				assert.EqualValues(t, 7000, sub.AmountUsed)
				assert.Equal(t, 38000, tk.RemainQuota)
				assert.Equal(t, 7000, tk.UsedQuota)
				assert.False(t, model.GetBatchUpdateHealth().JournalPersisted)
				require.NoError(t, session.Settle(2000))
				assert.EqualValues(t, -8000, info.SubscriptionPostDelta)
				assert.Equal(t, 2000, session.GetCollectedQuota())
				model.FlushBatchUpdate()
			}
		})
	}
}

func TestRecoveryInterimBillReservesSharedFunds(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.enable_stream_quota_cutoff": "true", "quota_setting.max_overdraft_quota": "25000", "quota_setting.trust_quota": "0"})
	truncate(t)
	redis, batch := common.RedisEnabled, common.BatchUpdateEnabled
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	t.Cleanup(func() { common.RedisEnabled, common.BatchUpdateEnabled = redis, batch })
	u := model.User{Id: 970, Quota: 15000, Username: "interim970", AffCode: "970test", Status: common.UserStatusEnabled}
	tk := model.Token{Id: 971, UserId: u.Id, Key: "interim971", RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
	require.NoError(t, model.DB.Create(&u).Error)
	require.NoError(t, model.DB.Create(&tk).Error)
	var guards []*StreamQuotaGuard
	for range 2 {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{IsStream: true, UserId: u.Id, TokenId: tk.Id, TokenKey: tk.Key, ChannelMeta: &relaycommon.ChannelMeta{}, OriginModelName: "local", PriceData: types.PriceData{ModelRatio: 1, CompletionRatio: 50, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
		info.SetEstimatePromptTokens(250)
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 1500, info))
		guards = append(guards, NewStreamQuotaGuard(info))
	}
	report := `{"choices":[],"usage":{"completion_tokens":700}}`
	for range 2 {
		allowed, _, _ := guards[0].InspectFrame(report)
		require.True(t, allowed)
	}
	require.NoError(t, model.DB.First(&u, u.Id).Error)
	require.NoError(t, model.DB.First(&tk, tk.Id).Error)
	assert.Equal(t, -21750, u.Quota)
	assert.Equal(t, -21750, tk.RemainQuota)
	allowed, bill, _ := guards[1].InspectFrame(report)
	assert.False(t, allowed)
	assert.Contains(t, bill, "700")
	require.NoError(t, model.DB.First(&u, u.Id).Error)
	assert.Equal(t, -21750, u.Quota)
}
