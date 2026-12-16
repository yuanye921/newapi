package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
)

func MidjourneyErrorWrapper(code int, desc string) *dto.MidjourneyResponse {
	return &dto.MidjourneyResponse{
		Code:        code,
		Description: desc,
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *dto.MidjourneyResponseWithStatusCode {
	return &dto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(fmt.Sprintf("error: %s", text))
			text = "请求上游地址失败"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	CloseResponseBodyGracefully(resp)
	var errResponse dto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	err = common.Unmarshal(responseBody, &errResponse)
	if err != nil {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, fmt.Sprintf("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			newApiErr = NormalizeUpstreamRequestValidationError(newApiErr)
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	newApiErr = types.NewOpenAIError(errors.New(errResponse.ToMessage()), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	newApiErr = NormalizeUpstreamRequestValidationError(newApiErr)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

func NormalizeUpstreamRequestValidationError(newApiErr *types.NewAPIError) *types.NewAPIError {
	if !IsTemperatureTopPConflictError(newApiErr) {
		return newApiErr
	}
	newApiErr.StatusCode = http.StatusBadRequest
	types.ErrOptionWithSkipRetry()(newApiErr)
	return newApiErr
}

func IsTemperatureTopPConflictError(newApiErr *types.NewAPIError) bool {
	if newApiErr == nil {
		return false
	}
	message := strings.ToLower(newApiErr.Error())
	switch upstreamErr := newApiErr.RelayError.(type) {
	case types.OpenAIError:
		message += " " + strings.ToLower(upstreamErr.Message)
		message += " " + strings.ToLower(upstreamErr.Type)
		message += " " + strings.ToLower(fmt.Sprint(upstreamErr.Code))
	case *types.OpenAIError:
		if upstreamErr != nil {
			message += " " + strings.ToLower(upstreamErr.Message)
			message += " " + strings.ToLower(upstreamErr.Type)
			message += " " + strings.ToLower(fmt.Sprint(upstreamErr.Code))
		}
	case types.ClaudeError:
		message += " " + strings.ToLower(upstreamErr.Message)
		message += " " + strings.ToLower(upstreamErr.Type)
	case *types.ClaudeError:
		if upstreamErr != nil {
			message += " " + strings.ToLower(upstreamErr.Message)
			message += " " + strings.ToLower(upstreamErr.Type)
		}
	}
	return strings.Contains(message, "temperature") &&
		strings.Contains(message, "top_p") &&
		(strings.Contains(message, "cannot both") ||
			strings.Contains(message, "both be specified") ||
			strings.Contains(message, "only one"))
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *dto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

func TaskErrorWrapper(err error, code string, statusCode int) *dto.TaskError {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(fmt.Sprintf("error: %s", text))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text)
	}
	//避免暴露内部错误
	taskError := &dto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

var upstreamSensitiveLeakKeywords = []string{
	"insufficient_user_quota",
	"pre_consume_token_quota_failed",
	"low_quota_concurrency_limit",
	"insufficient_quota",
	"quota_not_enough",
	"credit balance is too low",
	"exceeded your current quota",
	"billing_hard_limit_reached",
	"billing_not_active",
	"account_deactivated",
	"account has been deactivated",
	"invalid_api_key",
	"incorrect api key",
	"api key not valid",
	"api_key_invalid",
	"new_api_panic",
	"channel:",
	"额度不足",
	"预扣费",
	"剩余额度",
	"余额不足",
	"欠费",
	"无效的令牌",
	"令牌已过期",
	"令牌状态不可用",
	"令牌额度已用尽",
	"用户已被封禁",
	"无可用渠道",
	"可用渠道失败",
	"可用渠道不存在",
	"无权访问",
}

var upstreamRequestIDPattern = regexp.MustCompile(`(?i)\s*\(request[ _-]?id:\s*[^)]*\)`)

func stripUpstreamMetadataAndRequestID(msg string, rawMetas ...[]byte) string {
	cleaned := strings.TrimSpace(msg)
	for _, meta := range rawMetas {
		if len(meta) == 0 {
			continue
		}
		suffix := fmt.Sprintf(" (%s)", meta)
		cleaned = strings.TrimSuffix(cleaned, suffix)
	}
	cleaned = upstreamRequestIDPattern.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

func normalizeRelayBrandType(errType string) string {
	lower := strings.ToLower(strings.TrimSpace(errType))
	if lower == "" || lower == "new_api_error" || lower == "one_api_error" || lower == "rix_api_error" || lower == "vo_api_error" {
		return string(types.ErrorTypeUpstreamError)
	}
	return errType
}

// RewriteUpstreamErrorForClient sanitizes errors returned after an upstream channel
// was invoked so upstream quota exhaustion, invalid channel keys, or nested relay
// fingerprints (e.g. "new_api_error" / trailing upstream request IDs) never leak to
// downstream API consumers. Raw errors remain intact for retry, auto-ban, and logs.
func RewriteUpstreamErrorForClient(newApiErr *types.NewAPIError, localRequestID string) *types.NewAPIError {
	if newApiErr == nil || !operation_setting.GetQuotaSetting().EnableUpstreamErrorRewrite {
		return newApiErr
	}

	combined := strings.ToLower(newApiErr.Error() + " " + string(newApiErr.GetErrorCode()) + " " + string(newApiErr.Metadata))
	var relayMeta []byte
	switch upstreamErr := newApiErr.RelayError.(type) {
	case types.OpenAIError:
		relayMeta = upstreamErr.Metadata
		combined += " " + strings.ToLower(upstreamErr.Message) + " " + strings.ToLower(upstreamErr.Type) + " " + strings.ToLower(fmt.Sprint(upstreamErr.Code)) + " " + strings.ToLower(string(upstreamErr.Metadata))
	case *types.OpenAIError:
		if upstreamErr != nil {
			relayMeta = upstreamErr.Metadata
			combined += " " + strings.ToLower(upstreamErr.Message) + " " + strings.ToLower(upstreamErr.Type) + " " + strings.ToLower(fmt.Sprint(upstreamErr.Code)) + " " + strings.ToLower(string(upstreamErr.Metadata))
		}
	case types.ClaudeError:
		combined += " " + strings.ToLower(upstreamErr.Message) + " " + strings.ToLower(upstreamErr.Type)
	case *types.ClaudeError:
		if upstreamErr != nil {
			combined += " " + strings.ToLower(upstreamErr.Message) + " " + strings.ToLower(upstreamErr.Type)
		}
	}

	shouldMaskAsUnavailable := newApiErr.StatusCode == http.StatusUnauthorized ||
		newApiErr.StatusCode == http.StatusPaymentRequired ||
		types.IsChannelError(newApiErr) ||
		newApiErr.GetErrorCode() == types.ErrorCodeDoRequestFailed

	if !shouldMaskAsUnavailable {
		for _, kw := range upstreamSensitiveLeakKeywords {
			if strings.Contains(combined, kw) {
				shouldMaskAsUnavailable = true
				break
			}
		}
	}

	if shouldMaskAsUnavailable {
		msg := "上游服务暂时繁忙或不可用，请稍后重试"
		if localRequestID != "" {
			msg = common.MessageWithRequestId(msg, localRequestID)
		}
		return types.WithOpenAIError(types.OpenAIError{
			Message: msg,
			Type:    string(types.ErrorTypeUpstreamError),
			Code:    string(types.ErrorCodeUpstreamServiceUnavailable),
		}, http.StatusServiceUnavailable)
	}

	// For non-sensitive upstream errors (e.g. 400 validation / 429 rate limit),
	// strip raw upstream metadata, embedded "(request id: ...)" substrings, and nested relay brand types.
	cleanBaseMsg := common.MaskSensitiveInfo(stripUpstreamMetadataAndRequestID(newApiErr.Error(), newApiErr.Metadata, relayMeta))
	if localRequestID != "" && cleanBaseMsg != "" {
		cleanBaseMsg = common.MessageWithRequestId(cleanBaseMsg, localRequestID)
	}

	cloned := *newApiErr
	cloned.Metadata = nil
	cloned.SetMessage(cleanBaseMsg)
	switch upstreamErr := cloned.RelayError.(type) {
	case types.OpenAIError:
		cleanMsg := common.MaskSensitiveInfo(stripUpstreamMetadataAndRequestID(upstreamErr.Message, newApiErr.Metadata, upstreamErr.Metadata))
		if localRequestID != "" && cleanMsg != "" {
			cleanMsg = common.MessageWithRequestId(cleanMsg, localRequestID)
		}
		cleanCode := upstreamErr.Code
		if codeStr, ok := cleanCode.(string); ok && strings.Contains(strings.ToLower(codeStr), "new_api") {
			cleanCode = string(types.ErrorTypeUpstreamError)
		}
		cloned.RelayError = types.OpenAIError{
			Message: cleanMsg,
			Type:    normalizeRelayBrandType(upstreamErr.Type),
			Param:   common.MaskSensitiveInfo(upstreamErr.Param),
			Code:    cleanCode,
		}
	case *types.OpenAIError:
		if upstreamErr != nil {
			cleanMsg := common.MaskSensitiveInfo(stripUpstreamMetadataAndRequestID(upstreamErr.Message, newApiErr.Metadata, upstreamErr.Metadata))
			if localRequestID != "" && cleanMsg != "" {
				cleanMsg = common.MessageWithRequestId(cleanMsg, localRequestID)
			}
			cleanCode := upstreamErr.Code
			if codeStr, ok := cleanCode.(string); ok && strings.Contains(strings.ToLower(codeStr), "new_api") {
				cleanCode = string(types.ErrorTypeUpstreamError)
			}
			cloned.RelayError = &types.OpenAIError{
				Message: cleanMsg,
				Type:    normalizeRelayBrandType(upstreamErr.Type),
				Param:   common.MaskSensitiveInfo(upstreamErr.Param),
				Code:    cleanCode,
			}
		}
	case types.ClaudeError:
		cleanMsg := common.MaskSensitiveInfo(stripUpstreamMetadataAndRequestID(upstreamErr.Message, newApiErr.Metadata))
		if localRequestID != "" && cleanMsg != "" {
			cleanMsg = common.MessageWithRequestId(cleanMsg, localRequestID)
		}
		cloned.RelayError = types.ClaudeError{
			Type:    normalizeRelayBrandType(upstreamErr.Type),
			Message: cleanMsg,
		}
	case *types.ClaudeError:
		if upstreamErr != nil {
			cleanMsg := common.MaskSensitiveInfo(stripUpstreamMetadataAndRequestID(upstreamErr.Message, newApiErr.Metadata))
			if localRequestID != "" && cleanMsg != "" {
				cleanMsg = common.MessageWithRequestId(cleanMsg, localRequestID)
			}
			cloned.RelayError = &types.ClaudeError{
				Type:    normalizeRelayBrandType(upstreamErr.Type),
				Message: cleanMsg,
			}
		}
	}
	return &cloned
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *dto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &dto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    apiErr.Err.Error(),
		StatusCode: apiErr.StatusCode,
		Error:      apiErr.Err,
	}
}
