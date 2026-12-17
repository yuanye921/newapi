package common

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestApplyInlinePostSystemOpenAI(t *testing.T) {
	tests := []struct {
		name         string
		messages     []dto.Message
		wantChanged  bool
		wantMessages []dto.Message
	}{
		{
			name:        "empty messages",
			messages:    nil,
			wantChanged: false,
		},
		{
			name: "leading system messages only stay untouched",
			messages: []dto.Message{
				{Role: "system", Content: "main preset"},
				{Role: "developer", Content: "character card"},
				{Role: "user", Content: "hello"},
			},
			wantChanged: false,
			wantMessages: []dto.Message{
				{Role: "system", Content: "main preset"},
				{Role: "developer", Content: "character card"},
				{Role: "user", Content: "hello"},
			},
		},
		{
			name: "mid-history and post-history system messages convert in place",
			messages: []dto.Message{
				{Role: "system", Content: "top card"},
				{Role: "user", Content: "turn 1"},
				{Role: "assistant", Content: "reply 1"},
				{Role: "system", Content: "depth-1 worldbook"},
				{Role: "user", Content: "turn 2"},
				{Role: "developer", Content: "depth-0 writing style"},
				{Role: "assistant", Content: "prefill start"},
			},
			wantChanged: true,
			wantMessages: []dto.Message{
				{Role: "system", Content: "top card"},
				{Role: "user", Content: "turn 1"},
				{Role: "assistant", Content: "reply 1"},
				{Role: "user", Content: "[System instruction]: depth-1 worldbook"},
				{Role: "user", Content: "turn 2"},
				{Role: "user", Content: "[System instruction]: depth-0 writing style"},
				{Role: "assistant", Content: "prefill start"},
			},
		},
		{
			name: "already prefixed post-history system does not double prefix",
			messages: []dto.Message{
				{Role: "user", Content: "turn 1"},
				{Role: "system", Content: "[System instruction]: keep single prefix"},
			},
			wantChanged: true,
			wantMessages: []dto.Message{
				{Role: "user", Content: "turn 1"},
				{Role: "user", Content: "[System instruction]: keep single prefix"},
			},
		},
		{
			name: "array content parts prefix first text block",
			messages: []dto.Message{
				{Role: "user", Content: "turn 1"},
				{
					Role: "system",
					Content: []any{
						map[string]any{"type": "text", "text": "depth-0 array rule"},
					},
				},
			},
			wantChanged: true,
			wantMessages: []dto.Message{
				{Role: "user", Content: "turn 1"},
				{
					Role: "user",
					Content: []any{
						map[string]any{"type": "text", "text": "[System instruction]: depth-0 array rule"},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &dto.GeneralOpenAIRequest{Messages: tt.messages}
			changed := ApplyInlinePostSystem(req)
			assert.Equal(t, tt.wantChanged, changed)
			if tt.wantMessages != nil {
				require.Equal(t, len(tt.wantMessages), len(req.Messages))
				for i := range tt.wantMessages {
					assert.Equal(t, tt.wantMessages[i].Role, req.Messages[i].Role)
					assert.Equal(t, tt.wantMessages[i].Content, req.Messages[i].Content)
				}
			}
			assert.False(t, ApplyInlinePostSystem(req), "second pass must be idempotent")
		})
	}
}

func TestApplyInlinePostSystemJSONPreservesVendorFields(t *testing.T) {
	t.Run("openai chat json", func(t *testing.T) {
		raw := []byte(`{
			"model": "gemini-2.5-pro",
			"vendor_top": {"keep": true},
			"messages": [
				{"role": "system", "content": "top system", "vendor_msg": 1},
				{"role": "user", "content": "user turn"},
				{"role": "system", "content": "post system", "vendor_msg": 2},
				{"role": "developer", "content": [{"type": "text", "text": "array post", "cache_control": {"type": "ephemeral"}}]}
			]
		}`)

		updated, changed, err := ApplyInlinePostSystemJSON(raw, types.RelayFormatOpenAI)
		require.NoError(t, err)
		require.True(t, changed)

		assert.True(t, gjson.GetBytes(updated, "vendor_top.keep").Bool())
		assert.Equal(t, "system", gjson.GetBytes(updated, "messages.0.role").String())
		assert.Equal(t, "top system", gjson.GetBytes(updated, "messages.0.content").String())
		assert.Equal(t, int64(1), gjson.GetBytes(updated, "messages.0.vendor_msg").Int())

		assert.Equal(t, "user", gjson.GetBytes(updated, "messages.2.role").String())
		assert.Equal(t, "[System instruction]: post system", gjson.GetBytes(updated, "messages.2.content").String())
		assert.Equal(t, int64(2), gjson.GetBytes(updated, "messages.2.vendor_msg").Int())

		assert.Equal(t, "user", gjson.GetBytes(updated, "messages.3.role").String())
		assert.Equal(t, "[System instruction]: array post", gjson.GetBytes(updated, "messages.3.content.0.text").String())
		assert.Equal(t, "ephemeral", gjson.GetBytes(updated, "messages.3.content.0.cache_control.type").String())

		second, changedAgain, err := ApplyInlinePostSystemJSON(updated, types.RelayFormatOpenAI)
		require.NoError(t, err)
		assert.False(t, changedAgain)
		assert.Equal(t, updated, second)
	})

	t.Run("responses input array", func(t *testing.T) {
		req := &dto.OpenAIResponsesRequest{
			Input: json.RawMessage(`[
				{"role":"developer","content":"leading instructions"},
				{"role":"user","content":"hello"},
				{"type":"message","role":"system","content":[{"type":"input_text","text":"bottom note"}]}
			]`),
		}

		require.True(t, ApplyInlinePostSystem(req))
		assert.Equal(t, "developer", gjson.GetBytes(req.Input, "0.role").String())
		assert.Equal(t, "user", gjson.GetBytes(req.Input, "2.role").String())
		assert.Equal(t, "[System instruction]: bottom note", gjson.GetBytes(req.Input, "2.content.0.text").String())
		assert.False(t, ApplyInlinePostSystem(req))
	})
}
