package openai

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesStreamAccountsForInterruptedUsage(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	const modelName = "claude-test"
	for _, tc := range []struct {
		name               string
		events             []string
		prompt, completion int
		meaningful, failed bool
	}{
		{name: "tool and reasoning deltas before disconnect", events: []string{
			`{"type":"response.created"}`,
			`{"type":"response.reasoning_summary_text.delta","delta":"Inspect the repository."}`,
			`{"type":"response.function_call_arguments.delta","delta":"{\"query\":\"example\"}"}`,
		}, prompt: 100, completion: service.CountTextToken(`Inspect the repository.{"query":"example"}`, modelName), meaningful: true},
		{name: "created then disconnect", events: []string{`{"type":"response.created"}`}, prompt: 100},
		{name: "terminal output only", events: []string{`{"type":"response.completed","response":{"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"final answer"}]}]}}`}, prompt: 100, completion: service.CountTextToken("final answer", modelName), meaningful: true},
		{name: "incomplete usage is authoritative", events: []string{`{"type":"response.incomplete","response":{"usage":{"input_tokens":31,"output_tokens":7,"total_tokens":38}}}`}, prompt: 31, completion: 7},
		{name: "explicit failure", events: []string{`{"type":"response.created"}`, `{"type":"response.failed","response":{"status":"failed"}}`}, failed: true},
		{name: "flat error", events: []string{`{"type":"response.created"}`, `{"type":"error","code":"server_error"}`}, failed: true},
		{name: "no events"},
		{name: "empty completed response retains reported prompt", events: []string{`{"type":"response.completed","response":{"usage":{"input_tokens":123,"output_tokens":0,"total_tokens":123}}}`, `[DONE]`}, prompt: 123},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body strings.Builder
			for _, event := range tc.events {
				body.WriteString("data: " + event + "\n\n")
			}
			c, _, resp, info := newResponsesChatTestContext(t, body.String(), true)
			info.UpstreamModelName = modelName
			info.SetEstimatePromptTokens(100)
			usage, err := OaiResponsesStreamHandler(c, info, resp)
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, tc.prompt, usage.PromptTokens)
			assert.Equal(t, tc.completion, usage.CompletionTokens)
			assert.Equal(t, tc.prompt+tc.completion, usage.TotalTokens)
			assert.Equal(t, tc.meaningful, info.HasMeaningfulOutput())
			assert.Equal(t, tc.failed, info.HasResponseFailed())
			if tc.name == "empty completed response retains reported prompt" {
				assert.True(t, info.HasCleanResponseEnd())
			}
		})
	}
}
