package common

import (
	"encoding/json"
	"strings"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
)

const inlineSystemInstructionPrefix = "[System instruction]:"

// ApplyInlinePostSystem converts system/developer messages that appear after the
// first non-system turn into in-place user messages prefixed with
// "[System instruction]: ". Leading system/developer messages remain untouched so
// top-level system prompts still map to upstream system instructions, while
// mid-conversation or post-history directives (e.g. SillyTavern depth prompts)
// keep their exact recency position across upstream protocol converters.
func ApplyInlinePostSystem(request any) bool {
	switch typed := request.(type) {
	case *dto.GeneralOpenAIRequest:
		return applyOpenAIInlinePostSystem(typed)
	case *dto.OpenAIResponsesRequest:
		return applyResponsesInlinePostSystem(typed)
	default:
		return false
	}
}

// ApplyInlinePostSystemJSON applies the same post-history system conversion to a
// raw JSON request body while preserving unknown vendor fields.
func ApplyInlinePostSystemJSON(data []byte, format types.RelayFormat) ([]byte, bool, error) {
	var root map[string]json.RawMessage
	if err := appcommon.Unmarshal(data, &root); err != nil {
		return nil, false, err
	}

	var changed bool
	switch format {
	case types.RelayFormatOpenAI:
		changed = applyOpenAIInlinePostSystemJSON(root)
	case types.RelayFormatOpenAIResponses:
		changed = applyResponsesInlinePostSystemJSON(root)
	default:
		return data, false, nil
	}

	if !changed {
		return data, false, nil
	}
	updated, err := appcommon.Marshal(root)
	if err != nil {
		return nil, false, err
	}
	return updated, true, nil
}

func isSystemOrDeveloperRole(role string) bool {
	normalized := strings.ToLower(strings.TrimSpace(role))
	return normalized == "system" || normalized == "developer"
}

func formatInlineSystemText(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return text
	}
	if strings.HasPrefix(trimmed, inlineSystemInstructionPrefix) {
		return text
	}
	return inlineSystemInstructionPrefix + " " + text
}

func applyOpenAIInlinePostSystem(request *dto.GeneralOpenAIRequest) bool {
	if request == nil || len(request.Messages) == 0 {
		return false
	}

	seenConversationTurn := false
	changed := false
	for i := range request.Messages {
		if isSystemOrDeveloperRole(request.Messages[i].Role) {
			if !seenConversationTurn {
				continue
			}
			request.Messages[i].Role = "user"
			prefixOpenAIMessageContent(&request.Messages[i])
			changed = true
			continue
		}
		if strings.TrimSpace(request.Messages[i].Role) != "" {
			seenConversationTurn = true
		}
	}
	return changed
}

func prefixOpenAIMessageContent(msg *dto.Message) {
	if msg == nil || msg.Content == nil {
		return
	}

	switch typed := msg.Content.(type) {
	case string:
		msg.SetStringContent(formatInlineSystemText(typed))
	case []dto.MediaContent:
		cloned := make([]dto.MediaContent, len(typed))
		copy(cloned, typed)
		prefixed := false
		for i := range cloned {
			if cloned[i].Type == dto.ContentTypeText {
				cloned[i].Text = formatInlineSystemText(cloned[i].Text)
				prefixed = true
				break
			}
		}
		if !prefixed && len(cloned) > 0 {
			cloned = append([]dto.MediaContent{{
				Type: dto.ContentTypeText,
				Text: inlineSystemInstructionPrefix,
			}}, cloned...)
		}
		msg.SetMediaContent(cloned)
	case []any:
		cloned := make([]any, len(typed))
		copy(cloned, typed)
		prefixed := false
		for i, item := range cloned {
			if mediaItem, ok := item.(dto.MediaContent); ok && mediaItem.Type == dto.ContentTypeText {
				mediaItem.Text = formatInlineSystemText(mediaItem.Text)
				cloned[i] = mediaItem
				prefixed = true
				break
			}
			itemMap, ok := item.(map[string]any)
			if !ok || itemMap["type"] != dto.ContentTypeText {
				continue
			}
			clonedMap := make(map[string]any, len(itemMap))
			for k, v := range itemMap {
				clonedMap[k] = v
			}
			if text, ok := clonedMap["text"].(string); ok {
				clonedMap["text"] = formatInlineSystemText(text)
			}
			cloned[i] = clonedMap
			prefixed = true
			break
		}
		if !prefixed && len(cloned) > 0 {
			cloned = append([]any{map[string]any{
				"type": dto.ContentTypeText,
				"text": inlineSystemInstructionPrefix,
			}}, cloned...)
		}
		msg.Content = cloned
	}
}

func applyResponsesInlinePostSystem(request *dto.OpenAIResponsesRequest) bool {
	if request == nil {
		return false
	}
	updated, changed := rewriteResponsesPostSystemItems(request.Input)
	if changed {
		request.Input = updated
	}
	return changed
}

func applyOpenAIInlinePostSystemJSON(root map[string]json.RawMessage) bool {
	updated, changed := rewriteRawMessageArrayPostSystem(root["messages"], false)
	if changed {
		root["messages"] = updated
	}
	return changed
}

func applyResponsesInlinePostSystemJSON(root map[string]json.RawMessage) bool {
	updated, changed := rewriteResponsesPostSystemItems(root["input"])
	if changed {
		root["input"] = updated
	}
	return changed
}

func rewriteResponsesPostSystemItems(input json.RawMessage) (json.RawMessage, bool) {
	if appcommon.GetJsonType(input) != "array" {
		return input, false
	}
	return rewriteRawMessageArrayPostSystem(input, true)
}

func rewriteRawMessageArrayPostSystem(rawArray json.RawMessage, responsesMode bool) (json.RawMessage, bool) {
	var items []json.RawMessage
	if err := appcommon.Unmarshal(rawArray, &items); err != nil || len(items) == 0 {
		return rawArray, false
	}

	seenConversationTurn := false
	changed := false
	for i := range items {
		var itemMap map[string]json.RawMessage
		if err := appcommon.Unmarshal(items[i], &itemMap); err != nil {
			continue
		}

		var itemType string
		if rawType, hasType := itemMap["type"]; hasType {
			_ = appcommon.Unmarshal(rawType, &itemType)
		}
		if responsesMode && itemType != "" && itemType != "message" {
			seenConversationTurn = true
			continue
		}

		var role string
		if rawRole, hasRole := itemMap["role"]; hasRole {
			_ = appcommon.Unmarshal(rawRole, &role)
		}

		if isSystemOrDeveloperRole(role) {
			if !seenConversationTurn {
				continue
			}
			userRoleRaw, err := appcommon.Marshal("user")
			if err != nil {
				continue
			}
			itemMap["role"] = userRoleRaw
			if rawContent, hasContent := itemMap["content"]; hasContent {
				if updatedContent, ok := prefixRawMessageContent(rawContent); ok {
					itemMap["content"] = updatedContent
				}
			}
			rewritten, err := appcommon.Marshal(itemMap)
			if err != nil {
				continue
			}
			items[i] = rewritten
			changed = true
			continue
		}

		if strings.TrimSpace(role) != "" || (responsesMode && itemType != "") {
			seenConversationTurn = true
		}
	}

	if !changed {
		return rawArray, false
	}
	updated, err := appcommon.Marshal(items)
	if err != nil {
		return rawArray, false
	}
	return updated, true
}

func prefixRawMessageContent(rawContent json.RawMessage) (json.RawMessage, bool) {
	switch appcommon.GetJsonType(rawContent) {
	case "string":
		var str string
		if err := appcommon.Unmarshal(rawContent, &str); err != nil {
			return rawContent, false
		}
		updated, err := appcommon.Marshal(formatInlineSystemText(str))
		if err != nil {
			return rawContent, false
		}
		return updated, true
	case "array":
		var parts []json.RawMessage
		if err := appcommon.Unmarshal(rawContent, &parts); err != nil || len(parts) == 0 {
			return rawContent, false
		}
		prefixed := false
		for i := range parts {
			var partMap map[string]json.RawMessage
			if err := appcommon.Unmarshal(parts[i], &partMap); err != nil {
				continue
			}
			var partType string
			if rawType, ok := partMap["type"]; ok {
				_ = appcommon.Unmarshal(rawType, &partType)
			}
			if partType != dto.ContentTypeText && partType != "input_text" {
				continue
			}
			var text string
			if rawText, ok := partMap["text"]; ok {
				if err := appcommon.Unmarshal(rawText, &text); err == nil {
					if updatedText, mErr := appcommon.Marshal(formatInlineSystemText(text)); mErr == nil {
						partMap["text"] = updatedText
						if updatedPart, pErr := appcommon.Marshal(partMap); pErr == nil {
							parts[i] = updatedPart
							prefixed = true
							break
						}
					}
				}
			}
		}
		if !prefixed {
			prefixPart, err := appcommon.Marshal(map[string]string{
				"type": dto.ContentTypeText,
				"text": inlineSystemInstructionPrefix,
			})
			if err != nil {
				return rawContent, false
			}
			parts = append([]json.RawMessage{prefixPart}, parts...)
		}
		updated, err := appcommon.Marshal(parts)
		if err != nil {
			return rawContent, false
		}
		return updated, true
	default:
		return rawContent, false
	}
}
