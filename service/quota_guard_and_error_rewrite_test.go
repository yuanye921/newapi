package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/config"
	emptysetting "github.com/QuantumNous/new-api/setting/empty_response_compensation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func saveAndRestoreGlobalConfig(t *testing.T, overrides map[string]string) {
	t.Helper()
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(overrides))
}

func TestAcquireLowQuotaConcurrencySlotLimitsLowBalanceOnly(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{
		"quota_setting.low_quota_concurrency_threshold": "250000",
		"quota_setting.low_quota_max_concurrency":       "2",
	})
	require.NoError(t, model.DB.Exec("DELETE FROM users").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM tokens").Error)

	lowUser := model.User{
		Id:       501,
		Username: "low-balance-user",
		Password: "password",
		AffCode:  "low501",
		Status:   common.UserStatusEnabled,
		Quota:    50000,
	}
	highUser := model.User{
		Id:       502,
		Username: "high-balance-user",
		Password: "password",
		AffCode:  "high502",
		Status:   common.UserStatusEnabled,
		Quota:    1000000,
	}
	require.NoError(t, model.DB.Create(&lowUser).Error)
	require.NoError(t, model.DB.Create(&highUser).Error)

	lowInfo := &relaycommon.RelayInfo{
		UserId:         lowUser.Id,
		TokenUnlimited: true,
	}
	rel1, err1 := AcquireLowQuotaConcurrencySlot(lowInfo)
	require.Nil(t, err1)
	defer rel1()

	rel2, err2 := AcquireLowQuotaConcurrencySlot(lowInfo)
	require.Nil(t, err2)
	defer rel2()

	_, err3 := AcquireLowQuotaConcurrencySlot(lowInfo)
	require.NotNil(t, err3)
	assert.Equal(t, http.StatusTooManyRequests, err3.StatusCode)
	assert.Equal(t, types.ErrorCodeLowQuotaConcurrencyLimit, err3.GetErrorCode())

	rel1()
	rel4, err4 := AcquireLowQuotaConcurrencySlot(lowInfo)
	require.Nil(t, err4)
	rel4()

	highInfo := &relaycommon.RelayInfo{
		UserId:         highUser.Id,
		TokenUnlimited: true,
	}
	releases := make([]func(), 0, 5)
	for i := 0; i < 5; i++ {
		rel, apiErr := AcquireLowQuotaConcurrencySlot(highInfo)
		require.Nil(t, apiErr)
		releases = append(releases, rel)
	}
	for _, rel := range releases {
		rel()
	}
}

func TestStreamQuotaGuardCutsOffOnWalletOrTokenLimitAndSharesConcurrentBuffer(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{
		"quota_setting.enable_stream_quota_cutoff":      "true",
		"quota_setting.max_overdraft_quota":             "25000",
		"quota_setting.low_quota_concurrency_threshold": "250000",
		"quota_setting.low_quota_max_concurrency":       "2",
	})
	require.NoError(t, model.DB.Exec("DELETE FROM users").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM tokens").Error)

	// Case 1: Rich user wallet, but limited API token runs out -> must cut off on token quota alone (also tests nil ChannelMeta safety).
	richUser := model.User{
		Id:       601,
		Username: "rich-wallet-user",
		Password: "password",
		AffCode:  "rich601",
		Status:   common.UserStatusEnabled,
		Quota:    5000000,
	}
	limitedToken := model.Token{
		Id:             601,
		UserId:         richUser.Id,
		Key:            "streamcutofftoken00000000000000000000601",
		Name:           "limited-stream-key",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		RemainQuota:    15000,
		UnlimitedQuota: false,
	}
	require.NoError(t, model.DB.Create(&richUser).Error)
	require.NoError(t, model.DB.Create(&limitedToken).Error)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	tokenLimitedInfo := &relaycommon.RelayInfo{
		UserId:          richUser.Id,
		TokenId:         limitedToken.Id,
		TokenKey:        limitedToken.Key,
		TokenUnlimited:  false,
		IsStream:        true,
		OriginModelName: "claude-opus-test",
		PriceData: types.PriceData{
			ModelRatio:      10,
			CompletionRatio: 5,
			GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1},
		},
	}
	tokenLimitedInfo.UserSetting.BillingPreference = "wallet_only"
	tokenLimitedInfo.SetEstimatePromptTokens(100)

	require.Nil(t, PreConsumeBilling(ctx, 10000, tokenLimitedInfo))
	tokenGuard := NewStreamQuotaGuard(tokenLimitedInfo)
	require.NotNil(t, tokenGuard)

	smallChunk := `{"choices":[{"delta":{"content":"` + strings.Repeat("hello ", 25) + `"}}]}`
	assert.True(t, tokenGuard.AllowContinue(smallChunk))

	// 900 output tokens -> total (100 + 900*5)*10 = 46000 > token 15000 + 25000 overdraft buffer (40000) -> cuts off!
	overBudgetChunk := `{"type":"message_delta","usage":{"output_tokens":900}}`
	assert.False(t, tokenGuard.AllowContinue(overBudgetChunk))

	// Case 2: Two concurrent streams share the same wallet balance (40000) and overdraft buffer (25000).
	sharedUser := model.User{
		Id:       602,
		Username: "shared-stream-user",
		Password: "password",
		AffCode:  "shared602",
		Status:   common.UserStatusEnabled,
		Quota:    40000,
	}
	unlimitedToken := model.Token{
		Id:             602,
		UserId:         sharedUser.Id,
		Key:            "streamsharedtoken00000000000000000000602",
		Name:           "unlimited-stream-key",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}
	require.NoError(t, model.DB.Create(&sharedUser).Error)
	require.NoError(t, model.DB.Create(&unlimitedToken).Error)

	var sessions []*BillingSession
	var guards []*StreamQuotaGuard
	for i := 0; i < 2; i++ {
		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{},
			UserId:          sharedUser.Id,
			TokenId:         unlimitedToken.Id,
			TokenKey:        unlimitedToken.Key,
			TokenUnlimited:  true,
			IsStream:        true,
			OriginModelName: "review-stream-model",
			PriceData: types.PriceData{
				ModelRatio:      10,
				CompletionRatio: 5,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1},
			},
		}
		info.UserSetting.BillingPreference = "wallet_only"
		session, apiErr := NewBillingSession(ctx, info, 10000)
		require.Nil(t, apiErr)
		info.Billing = session
		sessions = append(sessions, session)
		g := NewStreamQuotaGuard(info)
		require.NotNil(t, g)
		guards = append(guards, g)
	}

	// Stream 1 grows to 50000 (reserves +40000 against remaining 20000 -> balance becomes -20000 >= -25000): allowed.
	require.True(t, guards[0].AllowContinue(`{"usage":{"output_tokens":1000}}`))
	// Stream 2 also tries to grow to 50000 (needs +40000, which would push balance to -60000 < -25000): cut off!
	require.False(t, guards[1].AllowContinue(`{"usage":{"output_tokens":1000}}`))

	require.NoError(t, sessions[0].Settle(50000))
	// Stream 2 was cut off before delivering the 1000-token chunk, settling at its 10000 pre-consumed quota.
	require.NoError(t, sessions[1].Settle(10000))

	remaining, err := model.GetUserQuota(sharedUser.Id, true)
	require.NoError(t, err)
	assert.Equal(t, -20000, remaining)
	assert.GreaterOrEqual(t, remaining, -25000)
}

func TestPrepareTieredBillingForSelectedGroupEnforcesAvailableWalletBalance(t *testing.T) {
	require.NoError(t, model.DB.Exec("DELETE FROM users").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM tokens").Error)

	user := model.User{
		Id:       603,
		Username: "tiered-retry-user",
		Password: "password",
		AffCode:  "tier603",
		Status:   common.UserStatusEnabled,
		Quota:    10000,
	}
	tok := model.Token{
		Id:             603,
		UserId:         user.Id,
		Key:            "tieredretrytoken00000000000000000000603",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&tok).Error)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		ChannelMeta:     &relaycommon.ChannelMeta{},
		UserId:          user.Id,
		TokenId:         tok.Id,
		TokenKey:        tok.Key,
		TokenUnlimited:  true,
		OriginModelName: "tiered-model",
		PriceData:       types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:               "tiered_expr",
			GroupRatio:                1,
			EstimatedQuotaBeforeGroup: 8000,
			EstimatedQuotaAfterGroup:  8000,
		},
	}
	info.UserSetting.BillingPreference = "wallet_only"

	require.Nil(t, PreConsumeBilling(ctx, 8000, info))
	info.PriceData.GroupRatioInfo.GroupRatio = 2

	apiErr := PrepareTieredBillingForSelectedGroup(ctx, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())

	remaining, err := model.GetUserQuota(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, 2000, remaining)
}

func TestRewriteUpstreamErrorForClientMasksSensitiveLeaksAndPreservesValidation(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{
		"quota_setting.enable_upstream_error_rewrite": "true",
	})

	upstreamQuotaErr := types.WithOpenAIError(types.OpenAIError{
		Message: "预扣费额度失败, 用户剩余额度: $-0.10, 需要预扣费额度: $0.05 (request id: upstream-req-1)",
		Type:    "new_api_error",
		Code:    "insufficient_user_quota",
	}, http.StatusForbidden)

	rewrittenQuota := RewriteUpstreamErrorForClient(upstreamQuotaErr, "local-req-1")
	require.NotNil(t, rewrittenQuota)
	assert.Equal(t, http.StatusServiceUnavailable, rewrittenQuota.StatusCode)
	oaiQuota := rewrittenQuota.ToOpenAIError()
	assert.Equal(t, "upstream_error", oaiQuota.Type)
	assert.Equal(t, string(types.ErrorCodeUpstreamServiceUnavailable), oaiQuota.Code)
	assert.NotContains(t, oaiQuota.Message, "$-0.10")
	assert.NotContains(t, oaiQuota.Message, "upstream-req-1")
	assert.Contains(t, oaiQuota.Message, "local-req-1")

	upstreamKeyErr := types.WithOpenAIError(types.OpenAIError{
		Message: "Incorrect API key provided: sk-proj-***.",
		Type:    "invalid_request_error",
		Code:    "invalid_api_key",
	}, http.StatusUnauthorized)

	rewrittenKey := RewriteUpstreamErrorForClient(upstreamKeyErr, "local-req-2")
	require.NotNil(t, rewrittenKey)
	assert.Equal(t, http.StatusServiceUnavailable, rewrittenKey.StatusCode)
	assert.NotContains(t, rewrittenKey.ToOpenAIError().Message, "API key")

	upstreamValidationErr := types.WithOpenAIError(types.OpenAIError{
		Message:  "messages.0.content: Field required (request id: upstream-req-3)",
		Type:     "new_api_error",
		Code:     "invalid_request_error",
		Metadata: []byte(`{"raw":"bad parameter (request id: review-up-772)","provider_name":"sample-provider"}`),
	}, http.StatusBadRequest)

	rewrittenVal := RewriteUpstreamErrorForClient(upstreamValidationErr, "local-req-3")
	require.NotNil(t, rewrittenVal)
	assert.Equal(t, http.StatusBadRequest, rewrittenVal.StatusCode)
	oaiVal := rewrittenVal.ToOpenAIError()
	assert.Equal(t, "upstream_error", oaiVal.Type)
	assert.Contains(t, oaiVal.Message, "messages.0.content: Field required")
	assert.NotContains(t, oaiVal.Message, "upstream-req-3")
	assert.NotContains(t, oaiVal.Message, "review-up-772")
	assert.NotContains(t, oaiVal.Message, "sample-provider")
	assert.Empty(t, oaiVal.Metadata)
	assert.Contains(t, oaiVal.Message, "local-req-3")
}

func TestShouldCopyUpstreamHeaderBlocksRelayFingerprints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	assert.False(t, ShouldCopyUpstreamHeader(ctx, "X-Oneapi-Request-Id", []string{"up-id-42"}))
	assert.Equal(t, "up-id-42", ctx.GetString(common.UpstreamRequestIdKey))

	for _, blocked := range []string{
		"X-New-Api-Version",
		"X-New-Api-Other-Ratios",
		"Auth-Version",
		"Set-Cookie",
		"Server",
		"Cf-Ray",
		"X-RateLimit-Remaining-Requests",
		"RateLimit-Remaining",
		"Content-Length",
	} {
		assert.False(t, ShouldCopyUpstreamHeader(ctx, blocked, []string{"val"}), "header %s should be blocked", blocked)
	}

	assert.True(t, ShouldCopyUpstreamHeader(ctx, "Content-Type", []string{"application/json"}))
	assert.True(t, ShouldCopyUpstreamHeader(ctx, "X-Reasoning-Included", []string{"true"}))
}

func TestStreamQuotaGuardFailsClosedOnReserveErrorAndReconcilesFailedRollback(t *testing.T) {
	saveAndRestoreGlobalConfig(t, map[string]string{
		"quota_setting.enable_stream_quota_cutoff": "true",
		"quota_setting.max_overdraft_quota":        "25000",
		"quota_setting.trust_quota":                "0",
	})
	require.NoError(t, model.DB.Exec("DELETE FROM users").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM tokens").Error)

	t.Run("db_error_during_stream_reserve_fails_closed", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		user := model.User{Id: 611, Username: "reserve-err-611", AffCode: "re611", Quota: 15000}
		tok := model.Token{Id: 611, UserId: 611, Key: "reserveerrkey000000000000000000000000611", RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
		require.NoError(t, model.DB.Create(&user).Error)
		require.NoError(t, model.DB.Create(&tok).Error)

		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{},
			UserId:          user.Id,
			TokenId:         tok.Id,
			TokenKey:        tok.Key,
			IsStream:        true,
			OriginModelName: "stream-err-model",
			PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 10000, info))

		guard := NewStreamQuotaGuard(info)
		require.NotNil(t, guard)

		require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register("test:reserve_outage", func(tx *gorm.DB) {
			tx.AddError(fmt.Errorf("db unavailable"))
		}))
		allowed := guard.AllowContinue(`{"usage":{"output_tokens":1000}}`)
		require.NoError(t, model.DB.Callback().Update().Remove("test:reserve_outage"))
		assert.False(t, allowed)
	})

	t.Run("failed_wallet_rollback_after_token_denial_is_refunded_at_settle", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		user := model.User{Id: 612, Username: "rollback-fail-612", AffCode: "rf612", Quota: 100000}
		tok := model.Token{Id: 612, UserId: 612, Key: "rollbackfailkey0000000000000000000000612", RemainQuota: 10000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
		require.NoError(t, model.DB.Create(&user).Error)
		require.NoError(t, model.DB.Create(&tok).Error)

		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{},
			UserId:          user.Id,
			TokenId:         tok.Id,
			TokenKey:        tok.Key,
			IsStream:        true,
			OriginModelName: "stream-rollback-model",
			PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 10000, info))

		guard := NewStreamQuotaGuard(info)
		require.NotNil(t, guard)

		userUpdates := 0
		require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register("test:reject_wallet_rollback", func(tx *gorm.DB) {
			if tx.Statement.Table == "users" {
				userUpdates++
				if userUpdates == 2 {
					tx.AddError(fmt.Errorf("wallet refund rejected"))
				}
			}
		}))
		allowed := guard.AllowContinue(`{"usage":{"output_tokens":1000}}`)
		require.NoError(t, model.DB.Callback().Update().Remove("test:reject_wallet_rollback"))

		require.False(t, allowed)
		require.Equal(t, 2, userUpdates)
		require.NoError(t, info.Billing.Settle(10000))

		remain, err := model.GetUserQuota(user.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 90000, remain)
	})
}

func TestRound4UnifiedSettlementCompensationAndScope(t *testing.T) {
	setupSession := func(t *testing.T, id int, wallet, token int, isStream bool) (*gin.Context, *relaycommon.RelayInfo) {
		t.Helper()
		truncate(t)
		require.NoError(t, model.DB.Exec("DELETE FROM users").Error)
		require.NoError(t, model.DB.Exec("DELETE FROM tokens").Error)
		require.NoError(t, model.DB.Exec("DELETE FROM channels").Error)
		require.NoError(t, model.LOG_DB.Exec("DELETE FROM logs").Error)

		user := model.User{Id: id, Username: fmt.Sprintf("r4-%d", id), AffCode: fmt.Sprintf("r4a%d", id), Status: common.UserStatusEnabled, Quota: wallet}
		tok := model.Token{Id: id, UserId: id, Key: fmt.Sprintf("round4tokenkey0000000000000000000000%d", id), Name: "r4", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: token}
		ch := model.Channel{Id: id, Name: "r4-ch", Key: "sk-test", Status: common.ChannelStatusEnabled}
		require.NoError(t, model.DB.Create(&user).Error)
		require.NoError(t, model.DB.Create(&tok).Error)
		require.NoError(t, model.DB.Create(&ch).Error)

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			StartTime:       time.Now(),
			RequestId:       fmt.Sprintf("req-%d", id),
			RelayMode:       relayconstant.RelayModeResponses,
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: id, UpstreamModelName: "review"},
			UserId:          id,
			TokenId:         id,
			TokenKey:        tok.Key,
			IsStream:        isStream,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "review",
			PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		info.SetEstimatePromptTokens(100)
		info.UserSetting.QuotaWarningThreshold = -1000000
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, PreConsumeBilling(ctx, 10000, info))
		if isStream {
			info.StreamStatus = relaycommon.NewStreamStatus()
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		}
		return ctx, info
	}

	saveAndRestoreGlobalConfig(t, map[string]string{
		"quota_setting.enable_stream_quota_cutoff": "true",
		"quota_setting.max_overdraft_quota":        "25000",
		"quota_setting.trust_quota":                "0",
	})
	oldLog := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = oldLog })

	for _, mode := range []string{"text", "audio", "realtime"} {
		t.Run("duplicate_final_bill_"+mode, func(t *testing.T) {
			ctx, info := setupSession(t, 641, 100000, 100000, true)
			info.PriceData.UsePrice = true
			info.PriceData.ModelPrice = 10000 / common.QuotaPerUnit
			for range 2 {
				switch mode {
				case "text":
					PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 100, TotalTokens: 100}, nil)
				case "audio":
					PostAudioConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 100, TotalTokens: 100}, "")
				case "realtime":
					PostWssConsumeQuota(ctx, info, "review", &dto.RealtimeUsage{InputTokens: 100, TotalTokens: 100}, "")
				}
			}
			var user model.User
			var token model.Token
			var channel model.Channel
			var logs []model.Log
			require.NoError(t, model.DB.First(&user, 641).Error)
			require.NoError(t, model.DB.First(&token, 641).Error)
			require.NoError(t, model.DB.First(&channel, 641).Error)
			require.NoError(t, model.LOG_DB.Where("user_id = ?", 641).Find(&logs).Error)
			assert.Equal(t, 90000, user.Quota)
			assert.Equal(t, 90000, token.RemainQuota)
			assert.Equal(t, 10000, user.UsedQuota)
			assert.Equal(t, 1, user.RequestCount)
			assert.EqualValues(t, 10000, channel.UsedQuota)
			require.Len(t, logs, 1)
			assert.Equal(t, 10000, logs[0].Quota)
		})
	}

	t.Run("wallet_cap_and_token_cap_settle_to_identical_collected_amount", func(t *testing.T) {
		ctx1, info1 := setupSession(t, 631, 15000, 100000, true)
		PostTextConsumeQuota(ctx1, info1, &dto.Usage{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100}, nil)
		var u1 model.User
		var tk1 model.Token
		var log1 model.Log
		require.NoError(t, model.DB.First(&u1, 631).Error)
		require.NoError(t, model.DB.First(&tk1, 631).Error)
		require.NoError(t, model.LOG_DB.Where("user_id = ?", 631).First(&log1).Error)
		assert.Equal(t, 40000, 15000-u1.Quota)
		assert.Equal(t, 40000, tk1.UsedQuota)
		assert.Equal(t, 40000, log1.Quota)

		ctx2, info2 := setupSession(t, 632, 100000, 15000, true)
		PostTextConsumeQuota(ctx2, info2, &dto.Usage{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100}, nil)
		var u2 model.User
		var tk2 model.Token
		var log2 model.Log
		require.NoError(t, model.DB.First(&u2, 632).Error)
		require.NoError(t, model.DB.First(&tk2, 632).Error)
		require.NoError(t, model.LOG_DB.Where("user_id = ?", 632).First(&log2).Error)
		assert.Equal(t, 40000, 100000-u2.Quota)
		assert.Equal(t, 40000, tk2.UsedQuota)
		assert.Equal(t, 40000, log2.Quota)
	})

	t.Run("audio_log_and_failed_settlement_log_reflect_actual_collected_quota", func(t *testing.T) {
		ctxAudio, infoAudio := setupSession(t, 633, 15000, 15000, true)
		audioUsage := &dto.Usage{PromptTokens: 5100, TotalTokens: 5100}
		audioUsage.PromptTokensDetails.TextTokens = 5100
		PostAudioConsumeQuota(ctxAudio, infoAudio, audioUsage, "")
		var logAudio model.Log
		var chAudio model.Channel
		require.NoError(t, model.LOG_DB.Where("user_id = ?", 633).First(&logAudio).Error)
		require.NoError(t, model.DB.First(&chAudio, 633).Error)
		assert.Equal(t, 40000, logAudio.Quota)
		assert.Equal(t, int64(51000), chAudio.UsedQuota)

		ctxFail, infoFail := setupSession(t, 634, 100000, 100000, true)
		failed := false
		require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register("test:settle_fail", func(tx *gorm.DB) {
			if !failed && tx.Statement.Table == "users" {
				failed = true
				tx.AddError(errors.New("simulated settlement write failed"))
			}
		}))
		PostTextConsumeQuota(ctxFail, infoFail, &dto.Usage{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100}, nil)
		require.NoError(t, model.DB.Callback().Update().Remove("test:settle_fail"))
		var uFail model.User
		var logFail model.Log
		require.NoError(t, model.DB.First(&uFail, 634).Error)
		require.NoError(t, model.LOG_DB.Where("user_id = ?", 634).First(&logFail).Error)
		assert.Equal(t, 10000, 100000-uFail.Quota)
		assert.Equal(t, 10000, uFail.UsedQuota)
		assert.Equal(t, 10000, logFail.Quota)
	})

	t.Run("empty_response_compensation_never_exceeds_collected_charge_and_non_stream_is_uncapped", func(t *testing.T) {
		require.NoError(t, model.DB.AutoMigrate(&model.EmptyResponseCompensation{}, &model.Redemption{}))
		t.Cleanup(func() { model.DB.Where("user_id = ?", 635).Delete(&model.EmptyResponseCompensation{}) })
		t.Cleanup(emptysetting.RefreshSnapshot)
		saveAndRestoreGlobalConfig(t, map[string]string{
			"quota_setting.enable_stream_quota_cutoff":                     "true",
			"quota_setting.max_overdraft_quota":                            "25000",
			"quota_setting.trust_quota":                                    "0",
			"empty_response_compensation_setting.enabled":                  "true",
			"empty_response_compensation_setting.model_ratios":             `{"review":100}`,
			"empty_response_compensation_setting.min_qualification_amount": "0",
		})
		emptysetting.RefreshSnapshot()

		ctxComp, infoComp := setupSession(t, 635, 15000, 15000, true)
		PostTextConsumeQuota(ctxComp, infoComp, &dto.Usage{PromptTokens: 5100, TotalTokens: 5100}, nil)
		var compRecord model.EmptyResponseCompensation
		require.NoError(t, model.DB.Where("request_id = ?", infoComp.RequestId).First(&compRecord).Error)
		assert.Equal(t, 40000, compRecord.OriginalQuota)
		claimRes, err := model.ClaimEmptyResponseCompensations(635, []int{compRecord.Id}, emptysetting.Get())
		require.NoError(t, err)
		assert.Equal(t, 40000, claimRes.CreditedQuota)
		afterClaim, err := model.GetUserQuota(635, true)
		require.NoError(t, err)
		assert.Equal(t, 15000, afterClaim)

		ctxNonStream, infoNonStream := setupSession(t, 636, 15000, 15000, false)
		PostTextConsumeQuota(ctxNonStream, infoNonStream, &dto.Usage{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100}, nil)
		assert.Nil(t, infoNonStream.OverdraftAudit)

		savedEnc := defaultTokenEncoder
		defaultTokenEncoder = nil
		t.Cleanup(func() { defaultTokenEncoder = savedEnc })
		assert.Positive(t, CountTextToken("fallback check", "o3-unlisted-custom-model"))
	})

	t.Run("token_reconcile_retry_zero_usage_refund_audit_and_subscription_token_floor", func(t *testing.T) {
		// 1. Token reconcile retry after transient failure does not re-charge wallet.
		ctxRetry, infoRetry := setupSession(t, 637, 15000, 100000, true)
		tokWrites := 0
		require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register("test:tok_reconcile_fail", func(tx *gorm.DB) {
			if tx.Statement.Table == "tokens" {
				tokWrites++
				if tokWrites == 2 {
					tx.AddError(errors.New("transient token refund error"))
				}
			}
		}))
		PostTextConsumeQuota(ctxRetry, infoRetry, &dto.Usage{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100}, nil)
		require.NoError(t, model.DB.Callback().Update().Remove("test:tok_reconcile_fail"))
		require.NoError(t, infoRetry.Billing.Settle(51000))
		var tkRetry model.Token
		var uRetry model.User
		require.NoError(t, model.DB.First(&tkRetry, 637).Error)
		require.NoError(t, model.DB.First(&uRetry, 637).Error)
		assert.Equal(t, 40000, 15000-uRetry.Quota)
		assert.Equal(t, 40000, tkRetry.UsedQuota)

		// A sustained outage still reports the outstanding hold, even after
		// the immediate pre-audit retry. A later retry must return it once.
		t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "zero-hold.json"))
		ctxZero, infoZero := setupSession(t, 638, 100000, 100000, true)
		require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register("test:zero_refund_fail", func(tx *gorm.DB) {
			if tx.Statement.Table == "users" {
				tx.AddError(errors.New("persistent user refund error"))
			}
		}))
		PostTextConsumeQuota(ctxZero, infoZero, &dto.Usage{}, nil)
		require.NoError(t, model.DB.Callback().Update().Remove("test:zero_refund_fail"))
		var logZero model.Log
		require.NoError(t, model.LOG_DB.Where("user_id = ?", 638).First(&logZero).Error)
		assert.Contains(t, logZero.Other, `"collected_quota":10000`)
		assert.Contains(t, logZero.Other, `"pending_refund_quota":10000`)
		require.NoError(t, infoZero.Billing.Settle(0))
		require.NoError(t, infoZero.Billing.Settle(0))
		var restored model.User
		require.NoError(t, model.DB.First(&restored, 638).Error)
		assert.Equal(t, 100000, restored.Quota)

		// 3. Subscription stream with a limited token enforces the token's -25000 overdraft floor.
		truncate(t)
		for _, table := range []any{&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}} {
			if !model.DB.Migrator().HasTable(table) {
				require.NoError(t, model.DB.Migrator().CreateTable(table))
				t.Cleanup(func() { require.NoError(t, model.DB.Migrator().DropTable(table)) })
			}
		}
		plan := model.SubscriptionPlan{Id: 639, Title: "sub-floor-plan"}
		require.NoError(t, model.DB.Create(&plan).Error)
		sub := model.UserSubscription{Id: 639, UserId: 639, PlanId: plan.Id, Status: "active", AmountTotal: 100000, StartTime: time.Now().Unix() - 60, EndTime: time.Now().Unix() + 3600}
		require.NoError(t, model.DB.Create(&sub).Error)
		t.Cleanup(func() {
			model.DB.Where("user_id = ?", 639).Delete(&model.SubscriptionPreConsumeRecord{})
			model.DB.Delete(&plan)
		})
		userSub := model.User{Id: 639, Username: "r5-sub-639", AffCode: "r5s639", Status: common.UserStatusEnabled, Quota: 100000}
		tokSub := model.Token{Id: 639, UserId: 639, Key: "round5subtokenkey00000000000000000000639", Name: "r5sub", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 15000}
		chSub := model.Channel{Id: 639, Name: "r5-sub-ch", Key: "sk-test", Status: common.ChannelStatusEnabled}
		require.NoError(t, model.DB.Create(&userSub).Error)
		require.NoError(t, model.DB.Create(&tokSub).Error)
		require.NoError(t, model.DB.Create(&chSub).Error)

		ctxSub, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctxSub.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		infoSub := &relaycommon.RelayInfo{
			StartTime:       time.Now(),
			RequestId:       "req-sub-639",
			RelayMode:       relayconstant.RelayModeResponses,
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 639, UpstreamModelName: "review"},
			UserId:          639,
			TokenId:         639,
			TokenKey:        tokSub.Key,
			IsStream:        true,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "review",
			PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		infoSub.UserSetting.BillingPreference = "subscription_only"
		require.Nil(t, PreConsumeBilling(ctxSub, 10000, infoSub))
		infoSub.StreamStatus = relaycommon.NewStreamStatus()
		infoSub.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		assert.NotNil(t, NewStreamQuotaGuard(infoSub))

		PostTextConsumeQuota(ctxSub, infoSub, &dto.Usage{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100}, nil)
		var afterTok model.Token
		require.NoError(t, model.DB.First(&afterTok, 639).Error)
		assert.GreaterOrEqual(t, afterTok.RemainQuota, -25000)
	})
}

func TestResponsesSnapshotsAtEarlyEOF(t *testing.T) {
	tracker := NewResponsesDeliveredTextTracker()
	for _, event := range []string{
		`{"type":"response.reasoning_summary_text.delta","item_id":"r","summary_index":0,"delta" : "first "}`,
		`{"type":"response.reasoning_summary_text.done","item_id":"r","summary_index":0,"text":"first summary"}`,
		`{"type":"response.reasoning_summary_part.done","item_id":"r","summary_index":0,"part":{"type":"summary_text","text":"first summary"}}`,
		`{"type":"response.reasoning_summary_text.done","item_id":"r","summary_index":1,"text":" second"}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"m","type":"message","content":[{"type":"output_text","text":" example"}]}}`,
		`{"type":"response.output_text.done","output_index":1,"item_id":"m","text":" example response.output_text.delta"}`,
	} {
		require.True(t, tracker.RecordForwardedFrame(event))
	}
	assert.Equal(t, "first summary second example response.output_text.delta", tracker.Text())
}
