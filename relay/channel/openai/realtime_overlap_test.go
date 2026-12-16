package openai

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamPlanRealtimeOverlappingInputs(t *testing.T) {
	for _, tc := range []struct{ name, done string }{
		{"local", `{"type":"response.done","response":{"id":"r1"}}`},
		{"provider", `{"type":"response.done","response":{"id":"r1","usage":{"output_tokens":1,"total_tokens":1}}}`},
		{"before first output", `{"type":"response.done","response":{"id":"r1","usage":{"output_tokens":1,"total_tokens":1}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info, _ := cancellationRelayFixture(t, 100000)
			require.Nil(t, service.PreConsumeBilling(ctx, 1000, info))
			caller, client := realtimeAccountingSocket(t)
			target, provider := realtimeAccountingSocket(t)
			info.ClientWs, info.TargetWs = client, target
			deadline := time.Now().Add(10 * time.Second)
			require.NoError(t, caller.SetReadDeadline(deadline))
			require.NoError(t, provider.SetReadDeadline(deadline))
			result := make(chan *dto.RealtimeUsage, 1)
			go func() { _, usage := OpenaiRealtimeHandler(ctx, info); result <- usage }()
			if tc.name == "before first output" {
				require.NoError(t, caller.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create"}`)))
				_, _, err := provider.ReadMessage()
				require.NoError(t, err)
			} else {
				require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","response_id":"r1","delta":"a"}`)))
				_, _, err := caller.ReadMessage()
				require.NoError(t, err)
			}
			input := "next question"
			create := `{"type":"conversation.item.create","item":{"type":"message","role":"user","id":"item2","content":[{"type":"input_text","text":"` + input + `"}]}}`
			require.NoError(t, caller.WriteMessage(websocket.TextMessage, []byte(create)))
			_, frame, err := provider.ReadMessage()
			require.NoError(t, err)
			assert.JSONEq(t, create, string(frame))
			for _, event := range []string{tc.done, strings.Replace(create, "item.create", "item.created", 1), `{"type":"response.done","response":{"id":"r2"}}`} {
				require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(event)))
				_, _, err = caller.ReadMessage()
				require.NoError(t, err)
			}
			require.NoError(t, provider.Close())
			usage := <-result
			require.NotNil(t, usage)
			assert.Equal(t, service.CountTextToken(input, "local"), usage.InputTokens)
			if tc.name == "local" {
				assert.Equal(t, service.CountTextToken("a", "local"), usage.OutputTokens)
			} else {
				assert.Equal(t, 1, usage.OutputTokens)
			}
		})
	}
}

func TestStreamPlanRealtimeRejectOnlyNewInput(t *testing.T) {
	ctx, info, db := cancellationRelayFixture(t, 15000)
	info.UserSetting.QuotaWarningThreshold = -1
	require.Nil(t, service.PreConsumeBilling(ctx, 1000, info))
	caller, client := realtimeAccountingSocket(t)
	target, provider := realtimeAccountingSocket(t)
	info.ClientWs, info.TargetWs = client, target
	require.NoError(t, caller.SetReadDeadline(time.Now().Add(10*time.Second)))
	result := make(chan *dto.RealtimeUsage, 1)
	go func() { _, usage := OpenaiRealtimeHandler(ctx, info); result <- usage }()
	require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"hello"}`)))
	_, _, err := caller.ReadMessage()
	require.NoError(t, err)
	create := `{"type":"conversation.item.create","item":{"type":"message","role":"user","id":"rejected","content":[{"type":"input_text","text":"` + strings.Repeat("word ", 100) + `"}]}}`
	require.NoError(t, caller.WriteMessage(websocket.TextMessage, []byte(create)))
	_, frame, err := caller.ReadMessage()
	require.NoError(t, err)
	require.Contains(t, string(frame), "quota_exceeded")
	for _, event := range []string{`{"type":"response.output_text.delta","delta":"rest"}`, `{"type":"response.done","response":{"id":"r1","usage":{"output_tokens":5,"total_tokens":5}}}`} {
		require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(event)))
		_, frame, err = caller.ReadMessage()
		require.NoError(t, err)
		assert.JSONEq(t, event, string(frame))
	}
	require.NoError(t, provider.Close())
	usage := <-result
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.TotalTokens)
	service.PostWssConsumeQuota(ctx, info, info.OriginModelName, usage, "")
	var user model.User
	require.NoError(t, db.First(&user, info.UserId).Error)
	assert.Equal(t, 5000, user.Quota)
}

func TestStreamPlanRealtimeFinalBill(t *testing.T) {
	ctx, info, db := cancellationRelayFixture(t, 20000)
	require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	plan := model.SubscriptionPlan{Title: "voice"}
	require.NoError(t, db.Create(&plan).Error)
	sub := model.UserSubscription{PlanId: plan.Id, UserId: info.UserId, Status: "active", EndTime: time.Now().Unix() + 3600, AmountTotal: 15000}
	require.NoError(t, db.Create(&sub).Error)
	info.StartTime = time.Now()
	info.UserSetting.QuotaWarningThreshold = -1
	info.UserSetting.BillingPreference = "subscription_only"
	info.RequestId = "voice-plan"
	require.Nil(t, service.PreConsumeBilling(ctx, 2000, info))
	caller, client := realtimeAccountingSocket(t)
	target, provider := realtimeAccountingSocket(t)
	info.ClientWs, info.TargetWs = client, target
	require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.done","response_id":"voice","text":"`+strings.Repeat("new ", 60)+`"}`)))
	require.NoError(t, provider.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"voice","usage":{"output_tokens":50,"total_tokens":50}}}`)))
	apiErr, usage := OpenaiRealtimeHandler(ctx, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Equal(t, 50, usage.TotalTokens)
	_, frame, err := caller.ReadMessage()
	require.NoError(t, err)
	assert.Contains(t, string(frame), "quota_exceeded")
	service.PostWssConsumeQuota(ctx, info, info.OriginModelName, usage, "")
	var user model.User
	var tk model.Token
	var channel model.Channel
	var bill model.Log
	require.NoError(t, db.First(&user, info.UserId).Error)
	require.NoError(t, db.First(&tk, info.TokenId).Error)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	require.NoError(t, db.First(&channel, info.ChannelId).Error)
	require.NoError(t, db.Where("user_id = ?", info.UserId).Last(&bill).Error)
	assert.EqualValues(t, 15000, sub.AmountUsed)
	assert.Equal(t, 15000, tk.UsedQuota)
	assert.Equal(t, 5000, tk.RemainQuota)
	assert.Equal(t, 20000, user.Quota)
	assert.Equal(t, 15000, user.UsedQuota)
	assert.Equal(t, 15000, bill.Quota)
	assert.Contains(t, bill.Other, `"uncollected_quota":85000`)
	assert.EqualValues(t, 100000, channel.UsedQuota)
}
