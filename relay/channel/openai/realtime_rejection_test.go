package openai

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFinalChargeRealtimeRejectedCreate(t *testing.T) {
	for _, name := range []string{"next input after error", "next input before error", "rejected middle request"} {
		t.Run(name, func(t *testing.T) {
			ctx, info, _ := cancellationRelayFixture(t, 500000)
			require.Nil(t, service.PreConsumeBilling(ctx, 2000, info))
			caller, client := realtimeAccountingSocket(t)
			target, provider := realtimeAccountingSocket(t)
			info.ClientWs, info.TargetWs = client, target
			deadline := time.Now().Add(10 * time.Second)
			require.NoError(t, caller.SetReadDeadline(deadline))
			require.NoError(t, provider.SetReadDeadline(deadline))
			result := make(chan *dto.RealtimeUsage, 1)
			go func() { _, usage := OpenaiRealtimeHandler(ctx, info); result <- usage }()
			exchange := func(from, to *websocket.Conn, frame string) {
				t.Helper()
				require.NoError(t, from.WriteMessage(websocket.TextMessage, []byte(frame)))
				_, data, err := to.ReadMessage()
				require.NoError(t, err)
				require.JSONEq(t, frame, string(data))
			}
			text := strings.Repeat("next ", 30)
			input := `{"type":"conversation.item.create","item":{"id":"next","type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}}`
			bad := `{"type":"response.create","event_id":"bad","response":{"instructions":"discard this rejected request"}}`
			good := `{"type":"response.create","event_id":"good"}`
			rejection := `{"type":"error","error":{"event_id":"bad","message":"rejected"}}`
			switch name {
			case "rejected middle request":
				exchange(caller, provider, `{"type":"response.create","event_id":"first"}`)
				exchange(caller, provider, input)
				exchange(caller, provider, bad)
				exchange(caller, provider, good)
				exchange(provider, caller, rejection)
				exchange(provider, caller, `{"type":"response.done","response":{"id":"first","usage":{"total_tokens":0}}}`)
			case "next input before error":
				exchange(caller, provider, bad)
				exchange(caller, provider, input)
				exchange(provider, caller, rejection)
				exchange(caller, provider, good)
			default:
				exchange(caller, provider, bad)
				exchange(provider, caller, `{"type":"error","error":{"message":"rejected"}}`)
				exchange(caller, provider, input)
				exchange(caller, provider, good)
			}
			exchange(provider, caller, `{"type":"response.output_text.delta","delta":"answer"}`)
			exchange(provider, caller, `{"type":"response.done","response":{"id":"good"}}`)
			require.NoError(t, provider.Close())
			usage := <-result
			require.NotNil(t, usage)
			assert.Equal(t, service.CountTextToken(text, "local"), usage.InputTokens)
			assert.Equal(t, service.CountTextToken("answer", "local"), usage.OutputTokens)
		})
	}
}

func TestFinalChargeRealtimeVoiceAndUnnamedText(t *testing.T) {
	_, info, _ := cancellationRelayFixture(t, 100000)
	var counter service.RealtimeTurnCounter
	item := dto.RealtimeItem{Type: "message", Role: "user", Content: []dto.RealtimeContent{{Type: "input_text", Text: "hello there"}}}
	count := func(event string, item dto.RealtimeItem) int {
		t.Helper()
		text, audio, err := counter.Count(info, dto.RealtimeEvent{Type: event, Item: &item}, "local")
		require.NoError(t, err)
		require.Zero(t, audio)
		return text
	}
	for range 2 {
		require.Equal(t, service.CountTextToken("hello there", "local"), count(dto.RealtimeEventTypeConversationCreate, item))
	}
	voice := dto.RealtimeItem{Id: "vad", Type: "message", Role: "user", Content: []dto.RealtimeContent{{Type: "input_audio"}}}
	assert.Zero(t, count(dto.RealtimeEventConversationItemCreated, voice))
	other := dto.RealtimeItem{Id: "other", Type: "message", Role: "user", Content: []dto.RealtimeContent{{Type: "input_text", Text: "a different message"}}}
	assert.Equal(t, service.CountTextToken("a different message", "local"), count(dto.RealtimeEventConversationItemCreated, other))
	counter.ResetTurn()
	for _, id := range []string{"echo1", "echo2"} {
		item.Id = id
		assert.Zero(t, count(dto.RealtimeEventConversationItemCreated, item))
	}
	item.Id = "new"
	assert.Equal(t, service.CountTextToken("hello there", "local"), count(dto.RealtimeEventConversationItemCreated, item))
}

func TestFinalChargeRealtimeUnrelatedErrorPreservesInlineInput(t *testing.T) {
	for _, tc := range []struct {
		name             string
		followUpClientOp string
		providerErr      string
	}{
		{
			name:             "error after non-create client command",
			followUpClientOp: `{"type":"input_audio_buffer.commit"}`,
			providerErr:      `{"type":"error","error":{"message":"buffer too small"}}`,
		},
		{
			name:        "async transcription error code immediately after create",
			providerErr: `{"type":"error","error":{"code":"input_audio_transcription_failed","message":"stt failed"}}`,
		},
		{
			name:        "session parameter unrelated to create",
			providerErr: `{"type":"error","error":{"code":"invalid_value","param":"session.audio.input.format"}}`,
		},
		{
			name:             "last queued create was already rejected by id",
			followUpClientOp: `{"type":"response.create","event_id":"queued","response":{"instructions":"ignored"}}`,
			providerErr:      `{"type":"error","error":{"message":"late notification"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info, _ := cancellationRelayFixture(t, 500000)
			require.Nil(t, service.PreConsumeBilling(ctx, 2000, info))
			caller, client := realtimeAccountingSocket(t)
			target, provider := realtimeAccountingSocket(t)
			info.ClientWs, info.TargetWs = client, target
			deadline := time.Now().Add(10 * time.Second)
			require.NoError(t, caller.SetReadDeadline(deadline))
			require.NoError(t, provider.SetReadDeadline(deadline))
			result := make(chan *dto.RealtimeUsage, 1)
			go func() { _, usage := OpenaiRealtimeHandler(ctx, info); result <- usage }()

			exchange := func(from, to *websocket.Conn, frame string) {
				t.Helper()
				require.NoError(t, from.WriteMessage(websocket.TextMessage, []byte(frame)))
				_, data, err := to.ReadMessage()
				require.NoError(t, err)
				require.JSONEq(t, frame, string(data))
			}

			inlinePrompt := strings.Repeat("inline_payload ", 40)
			create := `{"type":"response.create","event_id":"req_valid","response":{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"` + inlinePrompt + `"}]}]}}`
			exchange(caller, provider, create)
			if tc.followUpClientOp != "" {
				exchange(caller, provider, tc.followUpClientOp)
			}
			if strings.Contains(tc.followUpClientOp, "response.create") {
				exchange(provider, caller, `{"type":"error","error":{"event_id":"queued","message":"create rejected"}}`)
			}
			exchange(provider, caller, tc.providerErr)
			exchange(provider, caller, `{"type":"response.output_text.delta","response_id":"resp_ok","delta":"valid_answer"}`)
			exchange(provider, caller, `{"type":"response.done","response":{"id":"resp_ok"}}`)
			require.NoError(t, provider.Close())

			usage := <-result
			require.NotNil(t, usage)
			assert.Equal(t, service.CountTextToken(inlinePrompt, "local"), usage.InputTokens)
			assert.Equal(t, service.CountTextToken("valid_answer", "local"), usage.OutputTokens)
		})
	}
}
