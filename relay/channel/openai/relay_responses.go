package openai

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
	markResponsesMeaningfulOutput(info, &responsesResponse)

	if responsesResponse.HasImageGenerationCall() {
		c.Set("image_generation_call", true)
		c.Set("image_generation_call_quality", responsesResponse.GetQuality())
		c.Set("image_generation_call_size", responsesResponse.GetSize())
	}

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	// compute usage
	usage := dto.Usage{}
	if responsesResponse.Usage != nil {
		usage.PromptTokens = responsesResponse.Usage.InputTokens
		usage.CompletionTokens = responsesResponse.Usage.OutputTokens
		usage.TotalTokens = responsesResponse.Usage.TotalTokens
		if responsesResponse.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = responsesResponse.Usage.InputTokensDetails.CachedTokens
			usage.PromptTokensDetails.CacheWriteTokens = responsesResponse.Usage.InputTokensDetails.CacheWriteTokens
		}
	}
	if info == nil || info.ResponsesUsageInfo == nil || info.ResponsesUsageInfo.BuiltInTools == nil {
		return &usage, nil
	}
	// 解析 Tools 用量
	for _, tool := range responsesResponse.Tools {
		buildToolinfo, ok := info.ResponsesUsageInfo.BuiltInTools[common.Interface2String(tool["type"])]
		if !ok || buildToolinfo == nil {
			logger.LogError(c, fmt.Sprintf("BuiltInTools not found for tool type: %v", tool["type"]))
			continue
		}
		buildToolinfo.CallCount++
	}
	return &usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var usage = &dto.Usage{}
	var responseTextBuilder strings.Builder
	deliveredTracker := service.NewResponsesDeliveredTextTracker()
	var started bool

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, "failed to unmarshal stream response: "+err.Error())
			sr.Error(err)
			return
		}
		started = true
		if streamResponse.Type == "response.failed" || streamResponse.Type == "response.error" || streamResponse.Type == "error" {
			info.MarkResponseFailed()
		}
		if err := helper.ResponseChunkData(c, streamResponse, data); err != nil {
			sr.Stop(err)
			return
		}
		if (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") &&
			streamResponse.Response != nil && !info.HasResponseFailed() {
			sr.Done()
		}
		if deliveredTracker.RecordForwardedFrame(data) {
			info.MarkMeaningfulOutput()
		}
		// Keep the last cumulative bill for an early EOF or a later cutoff.
		// A provider's final response can still replace these estimates.
		running := streamResponse.Usage
		if streamResponse.Response != nil && streamResponse.Response.Usage != nil {
			running = streamResponse.Response.Usage
		}
		if running != nil {
			usage.PromptTokens = max(usage.PromptTokens, running.InputTokens)
			usage.CompletionTokens = max(usage.CompletionTokens, running.OutputTokens)
		}
		switch streamResponse.Type {
		case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
			if streamResponse.Response != nil {
				markResponsesMeaningfulOutput(info, streamResponse.Response)
				if responseTextBuilder.Len() == 0 {
					responseTextBuilder.WriteString(relayconvert.ExtractOutputTextFromResponses(streamResponse.Response))
				}
				if streamResponse.Response.Usage != nil {
					if streamResponse.Response.Usage.InputTokens != 0 {
						usage.PromptTokens = streamResponse.Response.Usage.InputTokens
					}
					if streamResponse.Response.Usage.OutputTokens != 0 {
						usage.CompletionTokens = streamResponse.Response.Usage.OutputTokens
					}
					if streamResponse.Response.Usage.TotalTokens != 0 {
						usage.TotalTokens = streamResponse.Response.Usage.TotalTokens
					}
					if streamResponse.Response.Usage.InputTokensDetails != nil {
						usage.PromptTokensDetails.CachedTokens = streamResponse.Response.Usage.InputTokensDetails.CachedTokens
						usage.PromptTokensDetails.CacheWriteTokens = streamResponse.Response.Usage.InputTokensDetails.CacheWriteTokens
					}
				}
				if streamResponse.Response.HasImageGenerationCall() {
					c.Set("image_generation_call", true)
					c.Set("image_generation_call_quality", streamResponse.Response.GetQuality())
					c.Set("image_generation_call_size", streamResponse.Response.GetSize())
				}
			}
		case dto.ResponsesOutputTypeItemDone:
			// 函数调用处理
			if streamResponse.Item != nil {
				if streamResponse.Item.Type == "function_call" || streamResponse.Item.Type == "computer_call" {
					info.MarkMeaningfulOutput()
				}
				switch streamResponse.Item.Type {
				case dto.BuildInCallWebSearchCall:
					if info != nil && info.ResponsesUsageInfo != nil && info.ResponsesUsageInfo.BuiltInTools != nil {
						if webSearchTool, exists := info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview]; exists && webSearchTool != nil {
							webSearchTool.CallCount++
						}
					}
				}
			}
		}
	})

	if usage.CompletionTokens == 0 {
		// 计算已放行且去重后的输出文本与工具参数 token 数量
		tempStr := deliveredTracker.Text()
		if tempStr == "" {
			tempStr = responseTextBuilder.String()
		}
		if len(tempStr) > 0 {
			// 非正常结束，使用输出文本的 token 数量
			completionTokens := service.CountTextToken(tempStr, info.UpstreamModelName)
			usage.CompletionTokens = completionTokens
		}
	}

	if usage.PromptTokens == 0 && (usage.CompletionTokens != 0 || (started && !info.HasResponseFailed())) {
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}

	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens

	return usage, nil
}

func markResponsesMeaningfulOutput(info *relaycommon.RelayInfo, response *dto.OpenAIResponsesResponse) {
	if info == nil || response == nil {
		return
	}
	for _, output := range response.Output {
		if strings.HasSuffix(output.Type, "_call") {
			info.MarkMeaningfulOutput()
			return
		}
		if strings.TrimSpace(output.Name) != "" || strings.TrimSpace(output.CallId) != "" || strings.TrimSpace(output.ArgumentsString()) != "" {
			info.MarkMeaningfulOutput()
			return
		}
		for _, content := range output.Content {
			if strings.TrimSpace(content.Text) != "" || strings.TrimSpace(content.Refusal) != "" {
				info.MarkMeaningfulOutput()
				return
			}
		}
		for _, summary := range output.Summary {
			if strings.TrimSpace(summary.Text) != "" {
				info.MarkMeaningfulOutput()
				return
			}
		}
	}
}

func markResponsesStreamMeaningfulOutput(info *relaycommon.RelayInfo, event *dto.ResponsesStreamResponse) {
	if info == nil || event == nil {
		return
	}
	markResponsesMeaningfulOutput(info, event.Response)
	if strings.TrimSpace(event.Delta) != "" {
		switch event.Type {
		case "response.output_text.delta", "response.refusal.delta",
			"response.reasoning_summary_text.delta", "response.reasoning_text.delta",
			"response.function_call_arguments.delta":
			info.MarkMeaningfulOutput()
			return
		}
	}
	if event.Item == nil {
		return
	}
	if strings.HasSuffix(event.Item.Type, "_call") ||
		strings.TrimSpace(event.Item.Name) != "" ||
		strings.TrimSpace(event.Item.CallId) != "" ||
		strings.TrimSpace(event.Item.ArgumentsString()) != "" {
		info.MarkMeaningfulOutput()
	}
}
