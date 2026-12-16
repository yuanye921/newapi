package openai

import (
	"encoding/base64"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func cancellationRelayFixture(t *testing.T, balance int) (*gin.Context, *relaycommon.RelayInfo, *gorm.DB) {
	t.Helper()
	t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "relay.json"))
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	oldDB, oldLog, redis, batch := model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled
	model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled = db, db, false, false
	qs := operation_setting.GetQuotaSetting()
	cutoff, overdraft, trust := qs.EnableStreamQuotaCutoff, qs.MaxOverdraftQuota, qs.TrustQuota
	qs.EnableStreamQuotaCutoff, qs.MaxOverdraftQuota, qs.TrustQuota = true, 0, 0
	t.Cleanup(func() {
		qs.EnableStreamQuotaCutoff, qs.MaxOverdraftQuota, qs.TrustQuota = cutoff, overdraft, trust
		model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled = oldDB, oldLog, redis, batch
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}))
	u := model.User{Id: 11, Username: "realtime", AffCode: "rt11", Quota: balance, Status: common.UserStatusEnabled}
	tk := model.Token{Id: 12, UserId: u.Id, Key: "rt-in", RemainQuota: balance, ExpiredTime: -1, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Create(&tk).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 13, Name: "rt", Key: "local"}).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{IsStream: true, UserId: u.Id, TokenId: tk.Id, TokenKey: tk.Key, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 13, UpstreamModelName: "local"}, OriginModelName: "gpt-4o-realtime-preview", InputAudioFormat: "pcm16", PriceData: types.PriceData{ModelRatio: 500, CompletionRatio: 4, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	info.UserSetting.BillingPreference = "wallet_only"
	return ctx, info, db
}

func TestCancellationRealtimeRefusesInputBeforeForward(t *testing.T) {
	text := strings.Repeat("word ", 100)
	for _, tc := range []struct{ name, input string }{
		{"text", `{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}}`},
		{"audio", `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 48000)) + `"}`},
		{"session", `{"type":"session.update","session":{"instructions":"` + text + `"}}`},
		{"create", `{"type":"response.create","response":{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}]}}`},
		{"create with context", `{"type":"response.create"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info, db := cancellationRelayFixture(t, 2000)
			info.SetEstimatePromptTokens(100)
			require.Nil(t, service.PreConsumeBilling(ctx, 1000, info))
			caller, client := realtimeAccountingSocket(t)
			target, provider := realtimeAccountingSocket(t)
			info.ClientWs, info.TargetWs = client, target
			require.NoError(t, caller.WriteMessage(websocket.TextMessage, []byte(tc.input)))
			if tc.name == "text" {
				require.NoError(t, caller.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create"}`)))
			}
			require.NoError(t, provider.SetReadDeadline(time.Now().Add(5*time.Second)))
			received := make(chan bool, 1)
			go func() {
				_, _, readErr := provider.ReadMessage()
				received <- readErr == nil
				_ = provider.Close()
			}()
			apiErr, total := OpenaiRealtimeHandler(ctx, info)
			require.Nil(t, apiErr)
			assert.False(t, <-received)
			require.NotNil(t, total)
			assert.Zero(t, total.TotalTokens)
			_, frame, err := caller.ReadMessage()
			require.NoError(t, err)
			assert.Contains(t, string(frame), "quota_exceeded")
			service.PostWssConsumeQuota(ctx, info, info.OriginModelName, total, "")
			var u model.User
			var tk model.Token
			require.NoError(t, db.First(&u, info.UserId).Error)
			require.NoError(t, db.First(&tk, info.TokenId).Error)
			assert.Equal(t, 2000, u.Quota)
			assert.Equal(t, 2000, tk.RemainQuota)
			assert.Zero(t, tk.UsedQuota)
		})
	}
}

func TestCancellationRealtimeFinalSnapshotWithoutUsage(t *testing.T) {
	ctx, info, db := cancellationRelayFixture(t, 2000)
	require.Nil(t, service.PreConsumeBilling(ctx, 1000, info))
	caller, client := realtimeAccountingSocket(t)
	target, provider := realtimeAccountingSocket(t)
	info.ClientWs, info.TargetWs = client, target
	prefix, suffix := strings.Repeat("short ", 60), strings.Repeat("extra ", 840)
	first := `{"type":"response.output_text.done","response_id":"r","item_id":"m","output_index":0,"text":"` + prefix + `"}`
	last := `{"type":"response.done","response":{"id":"r","output":[{"id":"m","content":[{"type":"output_text","text":"` + prefix + suffix + `"}]}]}}`
	for _, event := range []string{first, last} {
		require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(event)))
	}
	apiErr, total := OpenaiRealtimeHandler(ctx, info)
	require.Nil(t, apiErr)
	want := service.CountTextToken(prefix, "local") + service.CountTextToken(suffix, "local")
	require.Equal(t, want, total.OutputTokens)
	assert.Equal(t, want, total.TotalTokens)
	_, sent, err := caller.ReadMessage()
	require.NoError(t, err)
	assert.Contains(t, string(sent), "quota_exceeded")
	assert.NotContains(t, string(sent), "extra")
	_, _, err = caller.ReadMessage()
	require.Error(t, err)
	service.PostWssConsumeQuota(ctx, info, info.OriginModelName, total, "")
	var ch model.Channel
	var u model.User
	require.NoError(t, db.First(&ch, info.ChannelId).Error)
	require.NoError(t, db.First(&u, info.UserId).Error)
	assert.EqualValues(t, want*2000, ch.UsedQuota)
	assert.Zero(t, u.Quota)
}

func TestCancellationResponsesReasoningBudget(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	ctx, info, db := cancellationRelayFixture(t, 40000)
	info.RelayFormat = types.RelayFormatOpenAIResponses
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 50
	info.OriginModelName = "local"
	info.SetEstimatePromptTokens(250)
	require.Nil(t, service.PreConsumeBilling(ctx, 2000, info))
	data := `data: {"type":"response.output_item.done","item":{"type":"reasoning","summary":[]},"usage":{"input_tokens":250,"output_tokens":800}}

data: {"type":"response.output_text.delta","delta":"unpaid-answer"}

`
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(data)), StatusCode: 200}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.Equal(t, 800, usage.CompletionTokens)
	assert.NotContains(t, rec.Body.String(), "unpaid-answer")
	assert.Contains(t, rec.Body.String(), "quota_exceeded")
	service.PostTextConsumeQuota(c, info, usage, nil)
	var ch model.Channel
	require.NoError(t, db.First(&ch, info.ChannelId).Error)
	assert.EqualValues(t, 40250, ch.UsedQuota)
}
