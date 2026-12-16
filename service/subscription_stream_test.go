package service

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func subscriptionStreamFixture(t *testing.T, capacity, tokenBalance int, unlimited, batch bool) (*gin.Context, *relaycommon.RelayInfo, *BillingSession) {
	t.Helper()
	truncate(t)
	t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "stream.json"))
	saveAndRestoreGlobalConfig(t, map[string]string{"quota_setting.enable_stream_quota_cutoff": "true", "quota_setting.max_overdraft_quota": "0", "quota_setting.trust_quota": "0"})
	oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
	common.RedisEnabled, common.BatchUpdateEnabled = false, batch
	model.ResetBatchUpdaterForTest()
	t.Cleanup(func() {
		model.ResetBatchUpdaterForTest()
		common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch
	})
	sub := model.UserSubscription{UserId: 984, AmountUsed: 2000, AmountTotal: int64(capacity), Status: "active"}
	tk := model.Token{UserId: 984, Key: "stream-token", RemainQuota: tokenBalance - 2000, UsedQuota: 2000, UnlimitedQuota: unlimited, ExpiredTime: -1, Status: common.TokenStatusEnabled}
	require.NoError(t, model.DB.Create(&sub).Error)
	require.NoError(t, model.DB.Create(&tk).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{UserId: 984, TokenId: tk.Id, TokenKey: tk.Key, TokenUnlimited: unlimited, IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{}, OriginModelName: "local", PriceData: types.PriceData{ModelRatio: 1, CompletionRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	s := &BillingSession{relayInfo: info, funding: &SubscriptionFunding{subscriptionId: sub.Id, preConsumed: 2000, AmountTotal: sub.AmountTotal, AmountUsedAfter: 2000}, preConsumedQuota: 2000, tokenConsumed: 2000}
	s.syncRelayInfo()
	info.Billing = s
	return c, info, s
}

func TestStreamPlanReservationAndSettlement(t *testing.T) {
	for _, tc := range []struct {
		name               string
		total, token, want int
		unlimited          bool
	}{
		{"unlimited key", 15000, 0, 15000, true}, {"plan smaller", 15000, 20000, 15000, false}, {"key smaller", 30000, 11000, 11000, false}, {"unlimited plan", 0, 20000, 20000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, info, s := subscriptionStreamFixture(t, tc.total, tc.token, tc.unlimited, false)
			guard := NewStreamQuotaGuard(info)
			require.NotNil(t, guard)
			ok, _, _ := guard.InspectFrame(`{"usage":{"completion_tokens":8000},"choices":[]}`)
			require.True(t, ok)
			assert.Equal(t, 8000, s.GetPreConsumedQuota())
			assert.EqualValues(t, 8000, info.SubscriptionPreConsumed)
			ok, _, _ = guard.InspectFrame(`{"usage":{"completion_tokens":100000},"choices":[]}`)
			assert.False(t, ok)
			assert.Equal(t, 8000, s.GetPreConsumedQuota())
			require.NoError(t, s.Settle(100000))
			require.NoError(t, s.Settle(100000))
			var sub model.UserSubscription
			var tk model.Token
			require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
			require.NoError(t, model.DB.First(&tk, info.TokenId).Error)
			assert.EqualValues(t, tc.want, sub.AmountUsed)
			assert.Equal(t, tc.want, tk.UsedQuota)
			assert.Equal(t, tc.token-tc.want, tk.RemainQuota)
			assert.Equal(t, tc.want, s.GetCollectedQuota())
			assert.EqualValues(t, tc.want, info.SubscriptionPreConsumed+info.SubscriptionPostDelta)
			require.NotNil(t, info.OverdraftAudit)
			assert.Equal(t, 100000-tc.want, info.OverdraftAudit.UncollectedQuota)
		})
	}
}

func TestStreamPlanRealtimeAndRollback(t *testing.T) {
	c, info, s := subscriptionStreamFixture(t, 15000, 20000, false, false)
	turn := dto.RealtimeUsage{InputTokens: 6000, TotalTokens: 6000}
	turn.InputTokenDetails.TextTokens = 6000
	require.NoError(t, PreWssConsumeQuota(c, info, &turn))
	require.NoError(t, PreWssConsumeQuota(c, info, &turn))
	require.Error(t, PreWssConsumeQuota(c, info, &turn))
	var sub model.UserSubscription
	require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
	require.EqualValues(t, 12000, sub.AmountUsed)
	assert.Equal(t, 12000, info.RealtimeCumulativeQuota)
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("test:sub_key_error", func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			tx.AddError(errors.New("token write failed"))
		}
	}))
	ok, err := s.ReserveStreamQuota(14000, 0)
	require.NoError(t, model.DB.Callback().Update().Remove("test:sub_key_error"))
	require.Error(t, err)
	require.False(t, ok)
	require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
	assert.EqualValues(t, 12000, sub.AmountUsed)
	require.NoError(t, s.Settle(18000))
	assert.Equal(t, 15000, s.GetCollectedQuota())
}

func TestStreamPlanPendingTokenAndRefund(t *testing.T) {
	_, info, s := subscriptionStreamFixture(t, 15000, 20000, false, true)
	_, err := model.PreConsumeTokenRemainQuota(info.TokenId, info.TokenKey, 10000, false)
	require.NoError(t, err)
	ok, err := s.ReserveStreamQuota(12000, 0)
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = s.ReserveStreamQuota(10000, 0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.Settle(7000))
	model.FlushBatchUpdate()
	var sub model.UserSubscription
	var tk model.Token
	require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
	require.NoError(t, model.DB.First(&tk, info.TokenId).Error)
	assert.EqualValues(t, 7000, sub.AmountUsed)
	assert.Equal(t, 17000, tk.UsedQuota)
	assert.Equal(t, 3000, tk.RemainQuota)
}

func TestStreamPlanClaudeStops(t *testing.T) {
	for _, reason := range []string{"tool_use", "pause_turn", "stop_sequence", "refusal", "end_turn", "max_tokens"} {
		t.Run(reason, func(t *testing.T) {
			_, info, _ := subscriptionStreamFixture(t, 15000, 20000, false, false)
			frame := `{"type":"message_delta","delta":{"stop_reason":"` + reason + `","text":"redacted"},"usage":{"output_tokens":100000}}`
			ok, bill, drain := NewStreamQuotaGuard(info).InspectFrame(frame)
			assert.False(t, ok)
			assert.False(t, drain)
			assert.Contains(t, bill, `"stop_reason":"`+reason+`"`)
			assert.Contains(t, bill, `"output_tokens":100000`)
			assert.NotContains(t, bill, "redacted")
		})
	}
}
