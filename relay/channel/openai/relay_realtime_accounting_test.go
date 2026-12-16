package openai

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func realtimeAccountingSocket(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	ch := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			close(ch)
			return
		}
		ch <- conn
	}))
	t.Cleanup(server.Close)
	caller, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	peer := <-ch
	require.NotNil(t, peer)
	t.Cleanup(func() { _ = caller.Close(); _ = peer.Close() })
	return caller, peer
}

func TestRealtimeTurnIdentityAndLocalText(t *testing.T) {
	for _, tc := range []struct {
		name   string
		frames []string
		want   int
	}{
		{"repeated bill", []string{
			`{"type":"response.done","event_id":"a","response":{"id":"resp_1","usage":{"output_tokens":7,"total_tokens":7,"output_token_details":{"text_tokens":7}}}}`,
			`{"type":"response.done","event_id":"b","response":{"id":"resp_1","usage":{"output_tokens":7,"total_tokens":7,"output_token_details":{"text_tokens":7}}}}`,
			`{"type":"response.done","event_id":"c","response":{"id":"resp_2","usage":{"output_tokens":7,"total_tokens":7,"output_token_details":{"text_tokens":7}}}}`}, 14},
		{"counts without details", []string{`{"type":"response.done","response":{"id":"resp_3","usage":{"output_tokens":17}}}`}, 17},
		{"partial audio breakdown", []string{`{"type":"response.done","response":{"id":"resp_4","usage":{"output_tokens":17,"output_token_details":{"audio_tokens":5}}}}`}, 17},
		{"done before disconnect", []string{`{"type":"response.text.done","text":"a final sentence"}`}, service.CountTextToken("a final sentence", "local")},
		{"tool done before disconnect", []string{`{"type":"response.function_call_arguments.done","arguments":"tool arguments"}`}, service.CountTextToken("tool arguments", "local")},
		{"item only", []string{`{"type":"response.output_item.done","item":{"id":"i","content":[{"type":"output_text","text":"item only"}]}}`}, service.CountTextToken("item only", "local")},
		{"delta with two echoes", []string{`{"type":"response.output_text.delta","item_id":"i","delta":"a final sentence"}`, `{"type":"response.output_text.done","item_id":"i","text":"a final sentence"}`, `{"type":"response.output_item.done","item":{"id":"i","content":[{"type":"output_text","text":"a final sentence"}]}}`}, service.CountTextToken("a final sentence", "local")},
		{"text before disconnect", []string{`{"type":"response.output_text.delta","delta":"an unfinished reply"}`}, service.CountTextToken("an unfinished reply", "local")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, client := realtimeAccountingSocket(t)
			target, provider := realtimeAccountingSocket(t)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "local"}, UsePrice: true, ClientWs: client, TargetWs: target, PriceData: types.PriceData{UsePrice: true}}
			for _, data := range tc.frames {
				require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(data)))
			}
			require.NoError(t, provider.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
			apiErr, total := OpenaiRealtimeHandler(ctx, info)
			require.Nil(t, apiErr)
			require.NotNil(t, total)
			if tc.name == "partial audio breakdown" {
				assert.Equal(t, 12, total.OutputTokenDetails.TextTokens)
				assert.Equal(t, 5, total.OutputTokenDetails.AudioTokens)
			} else {
				assert.Equal(t, tc.want, total.OutputTokenDetails.TextTokens)
			}
			assert.Equal(t, tc.want, total.TotalTokens)
		})
	}
}

func TestRealtimeModelMappedPricingOverdraftTurnsAndUnansweredInput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:realtime_mapped_overdraft?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	prevDB, prevLogDB, prevRedis, prevBatch := model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled
	model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled = db, db, false, false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled, common.BatchUpdateEnabled = prevDB, prevLogDB, prevRedis, prevBatch
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}))

	qs := operation_setting.GetQuotaSetting()
	oldCutoff, oldOverdraft, oldTrust := qs.EnableStreamQuotaCutoff, qs.MaxOverdraftQuota, qs.TrustQuota
	qs.EnableStreamQuotaCutoff = true
	qs.MaxOverdraftQuota = 25000
	qs.TrustQuota = 0
	t.Cleanup(func() {
		qs.EnableStreamQuotaCutoff = oldCutoff
		qs.MaxOverdraftQuota = oldOverdraft
		qs.TrustQuota = oldTrust
	})

	// 1) Multi-turn Realtime session stays alive across response.done while within MaxOverdraftQuota.
	u1 := model.User{Id: 811, Username: "rt_u1", Quota: 15000, AffCode: "r811", Status: common.UserStatusEnabled}
	tk1 := model.Token{Id: 812, UserId: 811, Key: "rt-token-812", Status: common.TokenStatusEnabled, RemainQuota: 15000, ExpiredTime: -1}
	require.NoError(t, db.Create(&u1).Error)
	require.NoError(t, db.Create(&tk1).Error)

	_, client := realtimeAccountingSocket(t)
	target, provider := realtimeAccountingSocket(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{
		UserId:          u1.Id,
		TokenId:         tk1.Id,
		TokenKey:        tk1.Key,
		OriginModelName: "gpt-4o-realtime-preview",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "azure-internal-deployment"},
		ClientWs:        client,
		TargetWs:        target,
		PriceData: types.PriceData{
			ModelRatio:      500,
			CompletionRatio: 2,
			GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1},
		},
	}
	info.UserSetting.BillingPreference = "wallet_only"
	require.Nil(t, service.PreConsumeBilling(ctx, 1000, info))

	require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"`+strings.Repeat("hello ", 12)+`"}`)))
	require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"r1","usage":{"output_tokens":20,"total_tokens":20,"output_token_details":{"text_tokens":20}}}}`)))
	require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"r2","usage":{"output_tokens":5,"total_tokens":5,"output_token_details":{"text_tokens":5}}}}`)))
	require.NoError(t, provider.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))

	apiErr, total := OpenaiRealtimeHandler(ctx, info)
	require.Nil(t, apiErr)
	assert.Equal(t, 25, total.TotalTokens)

	for _, kind := range []string{"response.output_text.done", "response.function_call_arguments.done", "response.output_item.done"} {
		t.Run(kind, func(t *testing.T) {
			caller, client := realtimeAccountingSocket(t)
			target, provider := realtimeAccountingSocket(t)
			testCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
			testCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
			fresh := &relaycommon.RelayInfo{UserId: u1.Id, TokenId: tk1.Id, TokenKey: tk1.Key, OriginModelName: info.OriginModelName, ChannelMeta: info.ChannelMeta, ClientWs: client, TargetWs: target, PriceData: info.PriceData}
			fresh.UserSetting.BillingPreference = "wallet_only"
			// Restore this fixture for a separate connection.
			require.NoError(t, db.Model(&u1).Update("quota", 15000).Error)
			require.NoError(t, db.Model(&tk1).Updates(map[string]any{"remain_quota": 15000, "used_quota": 0}).Error)
			require.Nil(t, service.PreConsumeBilling(testCtx, 1000, fresh))
			text := strings.Repeat("oversized ", 500)
			event := map[string]any{"type": kind, "response_id": "cutoff"}
			switch kind {
			case "response.output_text.done":
				event["text"] = text
			case "response.function_call_arguments.done":
				event["arguments"] = text
			default:
				event["item"] = map[string]any{"id": "too-large", "arguments": text}
			}
			data, err := common.Marshal(event)
			require.NoError(t, err)
			require.NoError(t, provider.WriteMessage(websocket.TextMessage, data))
			withBill := kind != "response.function_call_arguments.done"
			ch := model.Channel{Id: 816, Name: "cutoff", Key: "local"}
			if withBill {
				require.NoError(t, db.Where("id = ?", ch.Id).Delete(&model.Channel{}).Error)
				require.NoError(t, db.Create(&ch).Error)
				fresh.ChannelId = ch.Id
				require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"different","usage":{"output_tokens":3}}}`)))
				require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"cutoff","usage":{"input_tokens":5,"output_tokens":50}}}`)))
			}
			require.NoError(t, provider.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
			apiErr, total := OpenaiRealtimeHandler(testCtx, fresh)
			require.Nil(t, apiErr)
			require.NoError(t, caller.SetReadDeadline(time.Now().Add(5*time.Second)))
			_, sent, err := caller.ReadMessage()
			require.NoError(t, err)
			assert.Contains(t, string(sent), "quota_exceeded")
			assert.NotContains(t, string(sent), "oversized")
			_, _, err = caller.ReadMessage()
			require.Error(t, err)
			if !withBill {
				assert.Equal(t, service.CountTextToken(text, fresh.UpstreamModelName), total.OutputTokens)
				return
			}
			require.Equal(t, 55, total.TotalTokens)
			service.PostWssConsumeQuota(testCtx, fresh, fresh.OriginModelName, total, "")
			require.NoError(t, db.First(&u1, u1.Id).Error)
			require.NoError(t, db.First(&tk1, tk1.Id).Error)
			require.NoError(t, db.First(&ch, ch.Id).Error)
			assert.Equal(t, -25000, u1.Quota)
			assert.Equal(t, -25000, tk1.RemainQuota)
			assert.Equal(t, 40000, tk1.UsedQuota)
			assert.Equal(t, int64(102500), int64(ch.UsedQuota))
		})
	}

	// 2) Client setup/input frames without any provider response must not be billed on disconnect.
	callerConn, client2 := realtimeAccountingSocket(t)
	target2, provider2 := realtimeAccountingSocket(t)
	ctx2, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx2.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info2 := &relaycommon.RelayInfo{
		OriginModelName: "gpt-4o-realtime-preview",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "azure-internal-deployment"},
		UsePrice:        true,
		ClientWs:        client2,
		TargetWs:        target2,
		PriceData:       types.PriceData{UsePrice: true},
	}
	require.NoError(t, callerConn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.update","session":{"instructions":"system setup without response"}}`)))
	go func() {
		_, _, _ = provider2.ReadMessage()
		_ = provider2.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	}()
	_, total2 := OpenaiRealtimeHandler(ctx2, info2)
	assert.Zero(t, total2.TotalTokens)

	// 3) Model-mapped Realtime settlement must apply OriginModelName AudioRatio consistently with ConsumeLog.
	require.NoError(t, ratio_setting.UpdateAudioRatioByJSONString(`{"gpt-realtime-alias":20}`))
	u3 := model.User{Id: 813, Username: "rt_map", Quota: 100000, AffCode: "r813", Status: common.UserStatusEnabled}
	tk3 := model.Token{Id: 814, UserId: 813, Key: "rt-token-814", Status: common.TokenStatusEnabled, RemainQuota: 100000, ExpiredTime: -1}
	ch3 := model.Channel{Id: 815, Name: "rt-ch", Key: "k"}
	require.NoError(t, db.Create(&u3).Error)
	require.NoError(t, db.Create(&tk3).Error)
	require.NoError(t, db.Create(&ch3).Error)

	ctx3, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx3.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info3 := &relaycommon.RelayInfo{
		UserId:          u3.Id,
		TokenId:         tk3.Id,
		TokenKey:        tk3.Key,
		OriginModelName: "gpt-realtime-alias",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: ch3.Id, UpstreamModelName: "azure-internal-deployment"},
		PriceData:       types.PriceData{ModelRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
	}
	info3.UserSetting.BillingPreference = "wallet_only"
	require.Nil(t, service.PreConsumeBilling(ctx3, 100, info3))

	audioUsage := dto.RealtimeUsage{InputTokens: 1000, TotalTokens: 1000}
	audioUsage.InputTokenDetails.AudioTokens = 1000
	service.PostWssConsumeQuota(ctx3, info3, info3.UpstreamModelName, &audioUsage, "")

	var logRow model.Log
	require.NoError(t, db.Where("user_id = ?", u3.Id).Last(&logRow).Error)
	require.NoError(t, db.First(&u3, u3.Id).Error)
	assert.Equal(t, 20000, logRow.Quota)
	assert.Equal(t, 80000, u3.Quota)
	assert.Contains(t, logRow.Content, "音频倍率 20.00")
}

func TestLedgerRealtimeInputEcho(t *testing.T) {
	info := &relaycommon.RelayInfo{InputAudioFormat: "pcm16"}
	item := &dto.RealtimeItem{Id: "input-1", Role: "user", Type: "message", Content: []dto.RealtimeContent{{Type: "input_text", Text: "hello"}, {Type: "input_audio", Audio: strings.Repeat("AAAA", 16000)}}}
	var turn service.RealtimeTurnCounter
	text, audio, err := turn.Count(info, dto.RealtimeEvent{Type: dto.RealtimeEventTypeConversationCreate, Item: item}, "local")
	require.NoError(t, err)
	assert.Equal(t, service.CountTextToken("hello", "local"), text)
	assert.Equal(t, 27, audio)
	text, audio, err = turn.Count(info, dto.RealtimeEvent{Type: dto.RealtimeEventConversationItemCreated, Item: item}, "local")
	require.NoError(t, err)
	assert.Zero(t, text)
	assert.Zero(t, audio)
}
