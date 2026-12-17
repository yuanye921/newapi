package model_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModelRequiresPrefillCompatibility(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{model: "", want: false},
		{model: "test", want: false},
		{model: "gpt-6-sol", want: false},
		{model: "glm-5.3", want: false},
		{model: "deepseek-v4", want: false},
		// Gemini & Gemma models reject ending with a model turn
		{model: "gemini-2.5-pro", want: true},
		{model: "[ais逆]gemini-3.8-flash", want: true},
		{model: "[or]gemini-4-argon", want: true},
		{model: "google/gemini-4-neon", want: true},
		{model: "[or]gemma-4-31b", want: true},
		{model: "gemini-embedding-001", want: false},
		{model: "gemini-2.5-flash-preview-tts", want: false},
		// Legacy Claude models (<= 4.5) support native prefill
		{model: "claude-2.1", want: false},
		{model: "claude-3-5-sonnet-20241022", want: false},
		{model: "claude-3-7-sonnet-thinking", want: false},
		{model: "claude-sonnet-4-20250514", want: false},
		{model: "claude-opus-4-1-20250805", want: false},
		{model: "[薄甲逆]claude-sonnet-4-5", want: false},
		{model: "anthropic/claude-opus-4.5", want: false},
		// Claude 4.6+ / 5+ / Fable reject assistant prefill
		{model: "[按量MAXCC]claude-opus-4-6", want: true},
		{model: "[or]claude-opus-4-6", want: true},
		{model: "anthropic/claude-sonnet-4.6", want: true},
		{model: "claude-4.6-opus", want: true},
		{model: "anthropic.claude-opus-4-7-v1:0", want: true},
		{model: "[aws逆]claude-opus-4-8", want: true},
		{model: "[cursor]claude-sonnet-5-5", want: true},
		{model: "anthropic/claude-haiku-5.5", want: true},
		{model: "[按量MAXCC]claude-fable-5", want: true},
		{model: "claude-fable-5-2", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assert.Equal(t, tt.want, ModelRequiresPrefillCompatibility(tt.model))
		})
	}
}
