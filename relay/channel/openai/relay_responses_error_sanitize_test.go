package openai

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOaiResponsesStreamHandlerSanitizesUpstreamFailedEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	sseBody := "data: " + `{"type":"response.failed","response":{"error":{"type":"new_api_error","code":"insufficient_user_quota","message":"用户额度不足, 剩余额度: $-0.10 (request id: upstream-secret-id)"}}}` + "\n\n"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayFormat: types.RelayFormatOpenAIResponses,
	}

	_, apiErr := OaiResponsesStreamHandler(ctx, info, resp)
	require.Nil(t, apiErr)

	body := rec.Body.String()
	assert.NotContains(t, body, "upstream-secret-id")
	assert.NotContains(t, body, "$-0.10")
	assert.NotContains(t, body, "new_api_error")
	assert.Contains(t, body, "upstream_service_unavailable")
}

func TestOaiResponsesStreamHandlerSanitizesTopLevelFlatErrorAndCapturesLateUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	t.Run("flat_top_level_error_event", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		flatBody := "data: " + `{"type":"error","code":"insufficient_quota","message":"用户额度不足 (request id: upstream-flat-921)","param":null,"sequence_number":1}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(flatBody)),
		}
		info := &relaycommon.RelayInfo{
			IsStream:    true,
			RelayFormat: types.RelayFormatOpenAIResponses,
		}

		_, apiErr := OaiResponsesStreamHandler(ctx, info, resp)
		require.Nil(t, apiErr)
		assert.NotContains(t, rec.Body.String(), "upstream-flat-921")
		assert.Contains(t, rec.Body.String(), "upstream_service_unavailable")
		assert.Contains(t, rec.Body.String(), `"sequence_number":1`)
	})

	t.Run("late_reasoning_usage_recorded_before_cutoff_check", func(t *testing.T) {
		oldLog, oldDB, oldRedis, oldBatch := common.LogConsumeEnabled, model.DB, common.RedisEnabled, common.BatchUpdateEnabled
		common.LogConsumeEnabled = false
		common.RedisEnabled = false
		common.BatchUpdateEnabled = false
		t.Cleanup(func() {
			common.LogConsumeEnabled = oldLog
			model.DB = oldDB
			common.RedisEnabled = oldRedis
			common.BatchUpdateEnabled = oldBatch
		})

		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = sqlDB.Close()
		})
		sqlDB.SetMaxOpenConns(1)
		model.DB = db
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}))

		user := model.User{Id: 922, Username: "late-usage-922", AffCode: "lu922", Quota: 15000}
		tok := model.Token{Id: 922, UserId: 922, Key: "lateusagekey0000000000000000000000000922", RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Create(&tok).Error)

		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "o3-test"},
			UserId:          user.Id,
			TokenId:         tok.Id,
			TokenKey:        tok.Key,
			IsStream:        true,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "o3-test",
			PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		info.SetEstimatePromptTokens(100)
		info.UserSetting.QuotaWarningThreshold = 1
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, service.PreConsumeBilling(ctx, 10000, info))

		event1 := `{"type":"response.output_text.delta","delta":"OK"}`
		event2 := `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":100,"output_tokens":1000,"total_tokens":1100,"output_tokens_details":{"reasoning_tokens":999}}}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("data: " + event1 + "\n\ndata: " + event2 + "\n\n")),
		}

		usage, apiErr := OaiResponsesStreamHandler(ctx, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 1000, usage.CompletionTokens)
		assert.Contains(t, rec.Body.String(), "response.completed")

		service.PostTextConsumeQuota(ctx, info, usage, nil)
		remaining, err := model.GetUserQuota(info.UserId, true)
		require.NoError(t, err)
		assert.Equal(t, -25000, remaining)
		require.NotNil(t, info.OverdraftAudit)
		assert.Equal(t, 51000, info.OverdraftAudit.ActualQuota)
		assert.Equal(t, 40000, info.OverdraftAudit.ChargedQuota)
		assert.Equal(t, 11000, info.OverdraftAudit.UncollectedQuota)
	})

	for name, frame := range map[string]string{
		"chat_usage_after_cutoff":                                      `{"choices":[{"delta":{"content":"TEXT"}}]}`,
		"chat_usage_in_rejected_chunk":                                 `{"choices":[{"delta":{"content":"TEXT"}}],"usage":{"prompt_tokens":100,"completion_tokens":1000,"total_tokens":1100}}`,
		"oversized_content_delta_is_cut_off_before_delivery_to_client": `{"type":"response.output_text.delta","delta" : "TEXT"}`,
		"oversized_item_on_open":                                       `{"type":"response.output_item.added","item":{"id":"m","type":"message","content":[{"type":"output_text","text":"TEXT"}]}}`,
		"oversized_part_on_open":                                       `{"type":"response.content_part.added","item_id":"m","part":{"type":"output_text","text":"TEXT"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			oldLog, oldDB, oldRedis, oldBatch := common.LogConsumeEnabled, model.DB, common.RedisEnabled, common.BatchUpdateEnabled
			common.LogConsumeEnabled = false
			common.RedisEnabled = false
			common.BatchUpdateEnabled = false
			t.Cleanup(func() {
				common.LogConsumeEnabled = oldLog
				model.DB = oldDB
				common.RedisEnabled = oldRedis
				common.BatchUpdateEnabled = oldBatch
			})

			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = sqlDB.Close()
			})
			sqlDB.SetMaxOpenConns(1)
			model.DB = db
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}))

			user := model.User{Id: 923, Username: "large-delta-923", AffCode: "ld923", Quota: 15000}
			tok := model.Token{Id: 923, UserId: 923, Key: "largedeltakey000000000000000000000000923", RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, db.Create(&tok).Error)

			rec := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(rec)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

			info := &relaycommon.RelayInfo{
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "o3-test"},
				UserId:          user.Id,
				TokenId:         tok.Id,
				TokenKey:        tok.Key,
				IsStream:        true,
				RelayFormat:     types.RelayFormatOpenAIResponses,
				OriginModelName: "o3-test",
				PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			info.SetEstimatePromptTokens(100)
			info.UserSetting.QuotaWarningThreshold = -1000000
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, service.PreConsumeBilling(ctx, 10000, info))

			event1 := strings.Replace(frame, "TEXT", strings.Repeat("hello ", 1500), 1)
			progress := `{"type":"response.in_progress","response":{"usage":{"input_tokens":100,"output_tokens":150,"total_tokens":250}}}`
			event2 := `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":100,"output_tokens":1000,"total_tokens":1100}}}`
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("data: " + event1 + "\n\ndata: " + progress + "\n\ndata: " + event2 + "\n\n")),
			}

			if strings.HasPrefix(name, "chat_") {
				info.RelayFormat = types.RelayFormatOpenAI
				trailer := ""
				if name == "chat_usage_after_cutoff" {
					trailer = `data: {"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":1000,"total_tokens":1100}}` + "\n\n"
				}
				resp.Body = io.NopCloser(strings.NewReader("data: " + event1 + "\n\n" + trailer + "data: [DONE]\n\n"))
				usage, apiErr := OaiStreamHandler(ctx, info, resp)
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				assert.Equal(t, 1000, usage.CompletionTokens)
				assert.Equal(t, relaycommon.StreamEndReasonQuotaExceeded, info.StreamStatus.EndReason)
				assert.NotContains(t, rec.Body.String(), "hello ")
				service.PostTextConsumeQuota(ctx, info, usage, nil)
				require.NotNil(t, info.OverdraftAudit)
				assert.Equal(t, 51000, info.OverdraftAudit.ActualQuota)
				assert.Equal(t, 40000, info.OverdraftAudit.ChargedQuota)
				return
			}
			usage, apiErr := OaiResponsesStreamHandler(ctx, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 1000, usage.CompletionTokens)
			assert.Equal(t, relaycommon.StreamEndReasonQuotaExceeded, info.StreamStatus.EndReason)
			assert.Zero(t, strings.Count(rec.Body.String(), "hello "))
			assert.Contains(t, rec.Body.String(), "event: error")

			service.PostTextConsumeQuota(ctx, info, usage, nil)
			remaining, err := model.GetUserQuota(info.UserId, true)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, remaining, -25000)
		})
	}

	t.Run("terminal_completed_event_echoing_120_byte_already_streamed_text_preserves_usage", func(t *testing.T) {
		oldLog, oldDB, oldRedis, oldBatch := common.LogConsumeEnabled, model.DB, common.RedisEnabled, common.BatchUpdateEnabled
		common.LogConsumeEnabled = false
		common.RedisEnabled = false
		common.BatchUpdateEnabled = false
		t.Cleanup(func() {
			common.LogConsumeEnabled = oldLog
			model.DB = oldDB
			common.RedisEnabled = oldRedis
			common.BatchUpdateEnabled = oldBatch
		})

		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = sqlDB.Close()
		})
		sqlDB.SetMaxOpenConns(1)
		model.DB = db
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}))

		user := model.User{Id: 924, Username: "echo-120-924", AffCode: "ec924", Quota: 15000, Status: common.UserStatusEnabled}
		tok := model.Token{Id: 924, UserId: 924, Key: "echo120tokenkey0000000000000000000000924", RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
		ch := model.Channel{Id: 924, Name: "echo-ch", Key: "sk-test", Status: common.ChannelStatusEnabled}
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Create(&tok).Error)
		require.NoError(t, db.Create(&ch).Error)

		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, UpstreamModelName: "o3-test"},
			UserId:          user.Id,
			TokenId:         tok.Id,
			TokenKey:        tok.Key,
			IsStream:        true,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "o3-test",
			PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		info.SetEstimatePromptTokens(100)
		info.UserSetting.QuotaWarningThreshold = -1000000
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, service.PreConsumeBilling(ctx, 10000, info))

		echoWords := strings.Repeat("hello ", 20) // 120 bytes (> 64 bytes)
		deltaEvent := `{"type":"response.output_text.delta","delta":"` + echoWords + `"}`
		completeEvent := `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + echoWords + `"}]}],"usage":{"input_tokens":100,"output_tokens":1000,"total_tokens":1100,"output_tokens_details":{"reasoning_tokens":960}}}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("data: " + deltaEvent + "\n\ndata: " + completeEvent + "\n\n")),
		}

		usage, apiErr := OaiResponsesStreamHandler(ctx, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 1000, usage.CompletionTokens)
		assert.Contains(t, rec.Body.String(), "response.completed")

		service.PostTextConsumeQuota(ctx, info, usage, nil)
		require.NoError(t, db.First(&ch, ch.Id).Error)
		require.NoError(t, db.First(&user, user.Id).Error)
		assert.Equal(t, int64(51000), ch.UsedQuota)
		assert.Equal(t, -25000, user.Quota)
		require.NotNil(t, info.OverdraftAudit)
	})

	t.Run("reasoning_vs_answer_and_text_done_frames_withhold_unpaid_answer_while_harvesting_usage", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			firstFrame string
			finalText  string
		}{
			{
				name:       "reasoning_does_not_authorize_equal_length_answer",
				firstFrame: `{"type":"response.reasoning_summary_text.delta","delta":"` + strings.Repeat("think ", 360) + `"}`,
				finalText:  strings.Repeat("reply ", 360),
			},
			{
				name:       "output_text_done_cut_off_before_client_write_and_trailing_usage_harvested",
				firstFrame: `{"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"` + strings.Repeat("reply ", 730) + `"}`,
				finalText:  strings.Repeat("reply ", 730),
			},
			{
				name:       "new_short_suffix_with_over_budget_reported_usage_is_rejected",
				firstFrame: `{"type":"response.output_text.delta","delta":"OK"}`,
				finalText:  "OK reply ",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				oldLog, oldDB, oldRedis, oldBatch := common.LogConsumeEnabled, model.DB, common.RedisEnabled, common.BatchUpdateEnabled
				common.LogConsumeEnabled = false
				common.RedisEnabled = false
				common.BatchUpdateEnabled = false
				t.Cleanup(func() {
					common.LogConsumeEnabled = oldLog
					model.DB = oldDB
					common.RedisEnabled = oldRedis
					common.BatchUpdateEnabled = oldBatch
				})

				db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
				require.NoError(t, err)
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = sqlDB.Close() })
				sqlDB.SetMaxOpenConns(1)
				model.DB = db
				require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}))

				u := model.User{Id: 925, Username: "r5-925", AffCode: "r5925", Quota: 15000, Status: common.UserStatusEnabled}
				tok := model.Token{Id: 925, UserId: 925, Key: "round5streamkey0000000000000000000000925", RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
				ch := model.Channel{Id: 925, Name: "r5-ch", Key: "sk-test", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&u).Error)
				require.NoError(t, db.Create(&tok).Error)
				require.NoError(t, db.Create(&ch).Error)

				rec := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(rec)
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				info := &relaycommon.RelayInfo{
					ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, UpstreamModelName: "review"},
					UserId:          u.Id,
					TokenId:         tok.Id,
					TokenKey:        tok.Key,
					IsStream:        true,
					RelayFormat:     types.RelayFormatOpenAIResponses,
					OriginModelName: "review",
					PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
				}
				info.SetEstimatePromptTokens(100)
				info.UserSetting.QuotaWarningThreshold = -1000000
				info.UserSetting.BillingPreference = "wallet_only"
				require.Nil(t, service.PreConsumeBilling(ctx, 10000, info))

				completeFrame := `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + tc.finalText + `"}]}],"usage":{"input_tokens":100,"output_tokens":1000,"total_tokens":1100}}}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("data: " + tc.firstFrame + "\n\ndata: " + completeFrame + "\n\n")),
				}

				usage, apiErr := OaiResponsesStreamHandler(ctx, info, resp)
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				service.PostTextConsumeQuota(ctx, info, usage, nil)

				require.NoError(t, db.First(&ch, ch.Id).Error)
				require.NoError(t, db.First(&u, u.Id).Error)
				body := rec.Body.String()
				assert.Zero(t, strings.Count(body, "reply "))
				assert.Contains(t, body, "event: error")
				assert.NotContains(t, body, "response.completed")
				assert.Equal(t, 1000, usage.CompletionTokens)
				assert.Equal(t, int64(51000), ch.UsedQuota)
				assert.Equal(t, -25000, u.Quota)
			})
		}
	})

	t.Run("realtime_websocket_per_turn_and_post_settle_charges_once", func(t *testing.T) {
		ratio_setting.InitRatioSettings()
		modelName := "gpt-4o-realtime-preview"
		ratio, found, _ := ratio_setting.GetModelRatio(modelName)
		require.True(t, found)

		oldLog, oldDB, oldLogDB, oldRedis, oldBatch := common.LogConsumeEnabled, model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled
		common.LogConsumeEnabled = true
		common.RedisEnabled = false
		common.BatchUpdateEnabled = false
		t.Cleanup(func() {
			common.LogConsumeEnabled = oldLog
			model.DB = oldDB
			model.LOG_DB = oldLogDB
			common.RedisEnabled = oldRedis
			common.BatchUpdateEnabled = oldBatch
		})

		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		sqlDB.SetMaxOpenConns(1)
		model.DB = db
		model.LOG_DB = db
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}))

		u := model.User{Id: 926, Username: "rt-926", AffCode: "rt926", Quota: 100000, Status: common.UserStatusEnabled}
		tok := model.Token{Id: 926, UserId: 926, Key: "round5realtimekey00000000000000000000926", RemainQuota: 100000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
		ch := model.Channel{Id: 926, Name: "rt-ch", Key: "sk-test", Status: common.ChannelStatusEnabled}
		require.NoError(t, db.Create(&u).Error)
		require.NoError(t, db.Create(&tok).Error)
		require.NoError(t, db.Create(&ch).Error)

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/realtime", nil)
		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, UpstreamModelName: modelName},
			UserId:          u.Id,
			TokenId:         tok.Id,
			TokenKey:        tok.Key,
			IsStream:        true,
			RelayMode:       relayconstant.RelayModeRealtime,
			RelayFormat:     types.RelayFormatOpenAIRealtime,
			OriginModelName: modelName,
			UsingGroup:      "default",
			UserGroup:       "default",
			PriceData:       types.PriceData{ModelRatio: ratio, CompletionRatio: ratio_setting.GetCompletionRatio(modelName), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		info.UserSetting.QuotaWarningThreshold = -1000000
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, service.PreConsumeBilling(ctx, 10000, info))

		turn1 := &dto.RealtimeUsage{TotalTokens: 8000, InputTokens: 8000}
		turn1.InputTokenDetails.TextTokens = 8000
		turn2 := &dto.RealtimeUsage{TotalTokens: 8000, InputTokens: 8000}
		turn2.InputTokenDetails.TextTokens = 8000
		total := &dto.RealtimeUsage{}
		require.NoError(t, preConsumeUsage(ctx, info, turn1, total))
		require.NoError(t, preConsumeUsage(ctx, info, turn2, total))

		service.PostWssConsumeQuota(ctx, info, modelName, total, "")

		require.NoError(t, db.First(&u, u.Id).Error)
		require.NoError(t, db.First(&tok, tok.Id).Error)
		require.NoError(t, db.First(&ch, ch.Id).Error)
		var log model.Log
		require.NoError(t, db.Where("user_id = ? AND type = ?", u.Id, model.LogTypeConsume).First(&log).Error)
		assert.Equal(t, 40000, log.Quota)
		assert.Equal(t, 40000, 100000-u.Quota)
		assert.Equal(t, 40000, tok.UsedQuota)
		assert.Equal(t, int64(40000), ch.UsedQuota)
	})

	t.Run("realtime_denied_turn_does_not_double_accumulate_usage_and_done_slots_block_separate_items_and_tool_args", func(t *testing.T) {
		ratio_setting.InitRatioSettings()
		modelName := "gpt-4o-realtime-preview"
		ratio, found, _ := ratio_setting.GetModelRatio(modelName)
		require.True(t, found)

		oldLog, oldDB, oldLogDB, oldRedis, oldBatch, oldTimeout := common.LogConsumeEnabled, model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled, constant.StreamingTimeout
		common.LogConsumeEnabled = true
		common.RedisEnabled = false
		common.BatchUpdateEnabled = false
		constant.StreamingTimeout = 30
		t.Cleanup(func() {
			common.LogConsumeEnabled = oldLog
			model.DB = oldDB
			model.LOG_DB = oldLogDB
			common.RedisEnabled = oldRedis
			common.BatchUpdateEnabled = oldBatch
			constant.StreamingTimeout = oldTimeout
		})

		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		sqlDB.SetMaxOpenConns(1)
		model.DB = db
		model.LOG_DB = db
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}))

		u := model.User{Id: 927, Username: "rt-low-927", AffCode: "rt927", Quota: 15000, Status: common.UserStatusEnabled}
		tok := model.Token{Id: 927, UserId: 927, Key: "round6realtimekey00000000000000000000927", RemainQuota: 100000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
		ch := model.Channel{Id: 927, Name: "rt-ch-927", Key: "sk-test", Status: common.ChannelStatusEnabled}
		require.NoError(t, db.Create(&u).Error)
		require.NoError(t, db.Create(&tok).Error)
		require.NoError(t, db.Create(&ch).Error)

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/realtime", nil)
		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, UpstreamModelName: modelName},
			UserId:          u.Id,
			TokenId:         tok.Id,
			TokenKey:        tok.Key,
			IsStream:        true,
			RelayMode:       relayconstant.RelayModeRealtime,
			RelayFormat:     types.RelayFormatOpenAIRealtime,
			OriginModelName: modelName,
			UsingGroup:      "default",
			UserGroup:       "default",
			PriceData:       types.PriceData{ModelRatio: ratio, CompletionRatio: ratio_setting.GetCompletionRatio(modelName), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		info.UserSetting.QuotaWarningThreshold = -1000000
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, service.PreConsumeBilling(ctx, 10000, info))

		makeSocketPair := func() (*websocket.Conn, *websocket.Conn) {
			accepted := make(chan *websocket.Conn, 1)
			up := websocket.Upgrader{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, upErr := up.Upgrade(w, r, nil)
				require.NoError(t, upErr)
				accepted <- conn
			}))
			t.Cleanup(srv.Close)
			cli, _, dialErr := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			require.NoError(t, dialErr)
			peer := <-accepted
			t.Cleanup(func() { _ = cli.Close(); _ = peer.Close() })
			return cli, peer
		}

		_, customerSide := makeSocketPair()
		toUpstream, providerSide := makeSocketPair()
		info.ClientWs = customerSide
		info.TargetWs = toUpstream

		turn := &dto.RealtimeUsage{TotalTokens: 8000, InputTokens: 8000}
		turn.InputTokenDetails.TextTokens = 8000
		frame, err := common.Marshal(dto.RealtimeEvent{Type: dto.RealtimeEventTypeResponseDone, Response: &dto.RealtimeResponse{Usage: turn}})
		require.NoError(t, err)
		require.NoError(t, providerSide.WriteMessage(websocket.TextMessage, frame))
		require.NoError(t, providerSide.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))

		apiErr, total := OpenaiRealtimeHandler(ctx, info)
		require.Nil(t, apiErr)
		require.NotNil(t, total)
		assert.Equal(t, 8000, total.TotalTokens)

		service.PostWssConsumeQuota(ctx, info, modelName, total, "")
		require.NoError(t, db.First(&u, u.Id).Error)
		require.NoError(t, db.First(&ch, ch.Id).Error)
		assert.Equal(t, -5000, u.Quota)
		assert.Equal(t, int64(20000), ch.UsedQuota)

		// Also verify separate output items with identical text and function_call_arguments.done are withheld before delivery.
		text := strings.Repeat("reply ", 360)
		argsBytes, err := common.Marshal(map[string]any{"summary": strings.Repeat("reply ", 730)})
		require.NoError(t, err)
		for _, tc := range []struct {
			name   string
			frames []string
		}{
			{
				name: "separate_item",
				frames: []string{
					`{"type":"response.output_text.delta","item_id":"msg_first","output_index":0,"content_index":0,"delta":"` + text + `"}`,
					`{"type":"response.output_text.done","item_id":"msg_second","output_index":1,"content_index":0,"text":"` + text + `"}`,
					`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":100,"output_tokens":1000,"total_tokens":1100}}}`,
				},
			},
			{
				name: "tool_args_done",
				frames: []string{
					`{"type":"response.function_call_arguments.done","item_id":"fc_second","output_index":0,"arguments":` + func() string { b, _ := common.Marshal(string(argsBytes)); return string(b) }() + `}`,
					`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":100,"output_tokens":1000,"total_tokens":1100}}}`,
				},
			},
		} {
			uStream := model.User{Id: 928 + len(tc.name), Username: "s-" + tc.name, AffCode: tc.name[:6], Quota: 15000, Status: common.UserStatusEnabled}
			tokStream := model.Token{Id: uStream.Id, UserId: uStream.Id, Key: "round6streamkey000000000000000" + tc.name[:6], RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
			chStream := model.Channel{Id: uStream.Id, Name: "ch-" + tc.name, Key: "sk-test", Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&uStream).Error)
			require.NoError(t, db.Create(&tokStream).Error)
			require.NoError(t, db.Create(&chStream).Error)

			recS := httptest.NewRecorder()
			ctxS, _ := gin.CreateTestContext(recS)
			ctxS.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			infoS := &relaycommon.RelayInfo{
				StartTime:       time.Now(),
				ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: chStream.Id, UpstreamModelName: "review"},
				UserId:          uStream.Id,
				TokenId:         tokStream.Id,
				TokenKey:        tokStream.Key,
				IsStream:        true,
				RelayFormat:     types.RelayFormatOpenAIResponses,
				OriginModelName: "review",
				PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			infoS.SetEstimatePromptTokens(100)
			infoS.UserSetting.QuotaWarningThreshold = -1000000
			infoS.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, service.PreConsumeBilling(ctxS, 10000, infoS))

			sseResp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"))}
			streamUsage, sErr := OaiResponsesStreamHandler(ctxS, infoS, sseResp)
			require.Nil(t, sErr)
			require.NotNil(t, streamUsage)
			assert.Equal(t, 1000, streamUsage.CompletionTokens)
			bodyStr := recS.Body.String()
			assert.False(t, strings.Contains(bodyStr, "msg_second"))
			assert.False(t, strings.Contains(bodyStr, "fc_second"))
			assert.True(t, strings.Contains(bodyStr, "event: error"))
		}
	})

	t.Run("failed_output_object_args_first_delta_usage_harvest_and_eof_tool_estimation", func(t *testing.T) {
		oldLog, oldDB, oldRedis, oldBatch, oldTimeout := common.LogConsumeEnabled, model.DB, common.RedisEnabled, common.BatchUpdateEnabled, constant.StreamingTimeout
		common.LogConsumeEnabled = false
		common.RedisEnabled = false
		common.BatchUpdateEnabled = false
		constant.StreamingTimeout = 30
		t.Cleanup(func() {
			common.LogConsumeEnabled = oldLog
			model.DB = oldDB
			common.RedisEnabled = oldRedis
			common.BatchUpdateEnabled = oldBatch
			constant.StreamingTimeout = oldTimeout
		})

		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		sqlDB.SetMaxOpenConns(1)
		model.DB = db
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}))

		mustJSON := func(v any) string {
			b, mErr := common.Marshal(v)
			require.NoError(t, mErr)
			return string(b)
		}
		oversized := "round7-marker-" + strings.Repeat("reply ", 730)

		for idx, tc := range []struct {
			name   string
			frames []string
			isEOF  bool
			rawTxt string
		}{
			{
				name: "failed_with_oversized_output",
				frames: []string{
					mustJSON(map[string]any{
						"type": "response.failed",
						"response": map[string]any{
							"status": "failed",
							"error":  map[string]any{"type": "server_error", "code": "server_error", "message": "temporary error"},
							"output": []any{map[string]any{"id": "msg_1", "type": "message", "content": []any{map[string]any{"type": "output_text", "text": oversized}}}},
							"usage":  map[string]any{"input_tokens": 100, "output_tokens": 1000, "total_tokens": 1100},
						},
					}),
				},
			},
			{
				name: "object_arguments_in_output_item_done",
				frames: []string{
					mustJSON(map[string]any{
						"type":         "response.output_item.done",
						"output_index": 0,
						"item":         map[string]any{"id": "call_obj", "type": "function_call", "call_id": "c_1", "name": "fmt", "arguments": map[string]any{"message": oversized}},
					}),
					mustJSON(map[string]any{
						"type": "response.completed",
						"response": map[string]any{
							"status": "completed",
							"output": []any{map[string]any{"id": "call_obj", "type": "function_call", "call_id": "c_1", "name": "fmt", "arguments": map[string]any{"message": oversized}}},
							"usage":  map[string]any{"input_tokens": 100, "output_tokens": 1000, "total_tokens": 1100},
						},
					}),
				},
			},
			{
				name: "oversized_first_delta_harvests_trailing_usage",
				frames: []string{
					mustJSON(map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_1", "content_index": 0, "delta": oversized}),
					mustJSON(map[string]any{
						"type": "response.completed",
						"response": map[string]any{
							"status": "completed",
							"usage":  map[string]any{"input_tokens": 100, "output_tokens": 1000, "total_tokens": 1100},
						},
					}),
				},
			},
			{
				name:   "mcp_delta_eof_estimates_tokens",
				isEOF:  true,
				rawTxt: mustJSON(map[string]any{"message": "round7-marker-" + strings.Repeat("reply ", 120)}),
				frames: []string{
					mustJSON(map[string]any{"type": "response.mcp_call_arguments.delta", "output_index": 0, "item_id": "mcp_1", "delta": mustJSON(map[string]any{"message": "round7-marker-" + strings.Repeat("reply ", 120)})}),
				},
			},
			{
				name:   "function_args_done_eof_estimates_tokens",
				isEOF:  true,
				rawTxt: mustJSON(map[string]any{"message": "round7-marker-" + strings.Repeat("reply ", 120)}),
				frames: []string{
					mustJSON(map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": "fc_1", "arguments": mustJSON(map[string]any{"message": "round7-marker-" + strings.Repeat("reply ", 120)})}),
				},
			},
		} {
			uid := 960 + idx
			u := model.User{Id: uid, Username: fmt.Sprintf("r7-%d", uid), AffCode: fmt.Sprintf("r7%d", uid), Quota: 15000, Status: common.UserStatusEnabled}
			tok := model.Token{Id: uid, UserId: uid, Key: fmt.Sprintf("round7streamkey0000000000000000000%d", uid), RemainQuota: 15000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
			ch := model.Channel{Id: uid, Name: fmt.Sprintf("ch-%d", uid), Key: "sk-test", Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&u).Error)
			require.NoError(t, db.Create(&tok).Error)
			require.NoError(t, db.Create(&ch).Error)

			rec := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(rec)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				StartTime:       time.Now(),
				RelayMode:       relayconstant.RelayModeResponses,
				ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch.Id, UpstreamModelName: "review"},
				UserId:          u.Id,
				TokenId:         tok.Id,
				TokenKey:        tok.Key,
				IsStream:        true,
				RelayFormat:     types.RelayFormatOpenAIResponses,
				OriginModelName: "review",
				PriceData:       types.PriceData{ModelRatio: 10, CompletionRatio: 5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			info.SetEstimatePromptTokens(100)
			info.UserSetting.QuotaWarningThreshold = -1000000
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, service.PreConsumeBilling(ctx, 10000, info))

			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"))}
			streamUsage, sErr := OaiResponsesStreamHandler(ctx, info, resp)
			require.Nil(t, sErr)
			require.NotNil(t, streamUsage)
			service.PostTextConsumeQuota(ctx, info, streamUsage, nil)

			require.NoError(t, db.First(&ch, ch.Id).Error)
			gotBody := rec.Body.String()
			if tc.isEOF {
				assert.True(t, strings.Contains(gotBody, "round7-marker-"), tc.name)
				assert.True(t, info.HasMeaningfulOutput(), tc.name)
				assert.Equal(t, service.CountTextToken(tc.rawTxt, "review"), streamUsage.CompletionTokens, tc.name)
			} else {
				assert.False(t, strings.Contains(gotBody, "round7-marker-"), tc.name)
				assert.Equal(t, 1000, streamUsage.CompletionTokens, tc.name)
				assert.Equal(t, int64(51000), ch.UsedQuota, tc.name)
			}
		}
	})
}
