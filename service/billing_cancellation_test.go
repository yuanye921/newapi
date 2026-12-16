package service

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCancellationSubscriptionRefundAsOneUnit(t *testing.T) {
	for _, tc := range []struct {
		name, failedTable string
		restart, batch    bool
	}{
		{"package offline", "user_subscriptions", false, false},
		{"token offline", "tokens", true, true},
		{"request marker offline", "subscription_pre_consume_records", true, false},
		{"zero use", "tokens", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "cancel.json"))
			oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
			common.RedisEnabled, common.BatchUpdateEnabled = false, tc.batch
			model.ResetBatchUpdaterForTest()
			t.Cleanup(func() {
				model.ResetBatchUpdaterForTest()
				common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch
			})
			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.SubscriptionPreConsumeRecord{}))
			sub := model.UserSubscription{UserId: 980, AmountUsed: 33000, AmountTotal: 100000, Status: "active"}
			require.NoError(t, db.Create(&sub).Error)
			record := model.SubscriptionPreConsumeRecord{RequestId: common.GetUUID(), UserId: sub.UserId, UserSubscriptionId: sub.Id, PreConsumed: 10000, Status: "consumed"}
			require.NoError(t, db.Create(&record).Error)
			t.Cleanup(func() { db.Delete(&record) })
			tk := model.Token{UserId: sub.UserId, Key: "cancel-token", RemainQuota: 27000, UsedQuota: 33000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
			require.NoError(t, db.Create(&tk).Error)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			info := &relaycommon.RelayInfo{UserId: sub.UserId, TokenId: tk.Id, TokenKey: tk.Key, SubscriptionId: sub.Id, RequestId: record.RequestId, BillingSource: BillingSourceSubscription}
			funding := &SubscriptionFunding{userId: sub.UserId, requestId: record.RequestId, subscriptionId: sub.Id, preConsumed: 10000, extraConsumed: 3000}
			session := &BillingSession{funding: funding, relayInfo: info, preConsumedQuota: 13000, extraReserved: 3000, tokenConsumed: 13000}
			info.Billing = session
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:cancel_outage", func(tx *gorm.DB) {
				if tx.Statement.Table == tc.failedTable {
					tx.AddError(errors.New("outage during cancellation"))
				}
			}))
			if tc.name == "zero use" {
				require.Error(t, session.Settle(0))
			} else {
				session.Refund(ctx)
				session.Refund(ctx)
			}
			require.NoError(t, db.Callback().Update().Remove("test:cancel_outage"))
			require.True(t, model.GetBatchUpdateHealth().JournalPersisted)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			require.NoError(t, db.First(&tk, tk.Id).Error)
			require.NoError(t, db.First(&record, record.Id).Error)
			assert.EqualValues(t, 33000, sub.AmountUsed)
			assert.Equal(t, 27000, tk.RemainQuota)
			assert.Equal(t, "consumed", record.Status)
			if tc.restart {
				model.ResetBatchUpdaterForTest()
				require.NoError(t, model.RecoverBatchUpdateJournal())
			} else {
				model.FlushBatchUpdate()
			}
			for range 2 {
				require.NoError(t, db.First(&sub, sub.Id).Error)
				require.NoError(t, db.First(&tk, tk.Id).Error)
				require.NoError(t, db.First(&record, record.Id).Error)
				assert.EqualValues(t, 20000, sub.AmountUsed)
				assert.Equal(t, 40000, tk.RemainQuota)
				assert.Equal(t, 20000, tk.UsedQuota)
				assert.Equal(t, "refunded", record.Status)
				assert.False(t, model.GetBatchUpdateHealth().JournalPersisted)
				// A fresh request handler can have a different journal ID. The original
				// request marker still protects the token and extra reservations.
				require.NoError(t, model.NewSubscriptionCancellation(record.RequestId, sub.Id, 10000, 3000, tk.Id, tk.Key, 13000).Apply())
				require.NoError(t, model.RefundSubscriptionPreConsume(record.RequestId))
			}
		})
	}
}

func TestCancellationStreamReportsShareBudget(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.enable_stream_quota_cutoff": "true", "quota_setting.max_overdraft_quota": "25000", "quota_setting.trust_quota": "0"})
	oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	t.Cleanup(func() { common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch })
	for _, tc := range []struct{ name, report, extra string }{
		{"reasoning", `{"type":"response.output_item.done","item":{"type":"reasoning","summary":[]},"usage":{"output_tokens":700}}`, `{"type":"response.output_text.delta","delta":"a"}`},
		{"nested reasoning", `{"type":"response.output_item.done","item":{"type":"reasoning","summary":[]},"response":{"usage":{"output_tokens":700}}}`, `{"type":"response.output_text.delta","delta":"a"}`},
		{"pause", `{"type":"message_delta","delta":{"stop_reason":"pause_turn"},"usage":{"output_tokens":700}}`, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"a"}}`},
		{"tool", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":700}}`, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"a"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			u := model.User{Username: "invisible-usage", AffCode: "invisible", Quota: 15000, Status: common.UserStatusEnabled}
			require.NoError(t, model.DB.Create(&u).Error)
			tk := model.Token{UserId: u.Id, Key: "invisible-usage-token", Status: common.TokenStatusEnabled, RemainQuota: 15000, ExpiredTime: -1}
			require.NoError(t, model.DB.Create(&tk).Error)
			var guards []*StreamQuotaGuard
			for range 2 {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
				info := &relaycommon.RelayInfo{IsStream: true, UserId: u.Id, TokenId: tk.Id, TokenKey: tk.Key, ChannelMeta: &relaycommon.ChannelMeta{}, OriginModelName: "local", PriceData: types.PriceData{ModelRatio: 1, CompletionRatio: 50, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
				info.UserSetting.BillingPreference = "wallet_only"
				info.SetEstimatePromptTokens(250)
				require.Nil(t, PreConsumeBilling(ctx, 2000, info))
				guards = append(guards, NewStreamQuotaGuard(info))
			}
			for range 2 {
				ok, _, _ := guards[0].InspectFrame(tc.report)
				require.True(t, ok)
			}
			require.NoError(t, model.DB.First(&u, u.Id).Error)
			require.NoError(t, model.DB.First(&tk, tk.Id).Error)
			assert.Equal(t, -22250, u.Quota)
			assert.Equal(t, -22250, tk.RemainQuota)
			ok, bill, drain := guards[1].InspectFrame(tc.report)
			assert.False(t, ok)
			assert.Contains(t, bill, "700")
			assert.Equal(t, tc.name != "pause" && tc.name != "tool", drain)
			ok, _, _ = guards[0].InspectFrame(tc.extra)
			require.True(t, ok)
			assert.Greater(t, guards[0].EstimatedQuota(), 35250)
			ok, bill, drain = guards[0].InspectFrame(strings.Replace(tc.report, "700", "800", 1))
			assert.False(t, ok)
			assert.Contains(t, bill, "800")
			assert.Equal(t, tc.name != "pause" && tc.name != "tool", drain)
			ok, _, _ = guards[0].InspectFrame(tc.extra)
			assert.False(t, ok)
			assert.Equal(t, 40250, guards[0].EstimatedQuota())
		})
	}
}
