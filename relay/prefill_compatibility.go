package relay

import (
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func inlinePostSystemEnabledForRequest(info *relaycommon.RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil || !info.ChannelSetting.InlinePostSystemEnabled {
		return false
	}
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		return info.RelayMode == relayconstant.RelayModeChatCompletions
	case types.RelayFormatOpenAIResponses:
		return info.RelayMode == relayconstant.RelayModeResponses
	default:
		return false
	}
}

func applyFinalInlinePostSystem(info *relaycommon.RelayInfo, data []byte) ([]byte, error) {
	if !inlinePostSystemEnabledForRequest(info) {
		return data, nil
	}
	updated, _, err := relaycommon.ApplyInlinePostSystemJSON(data, info.GetFinalRequestRelayFormat())
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func isPrefillCompatibilityActive(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	if info.ChannelMeta != nil && info.ChannelSetting.PrefillCompatibilityEnabled {
		return true
	}
	globalSettings := model_setting.GetGlobalSettings()
	if globalSettings.PrefillCompatibilityEnabled {
		return true
	}
	if !globalSettings.AutoPrefillCompatibilityEnabled {
		return false
	}
	if model_setting.ModelRequiresPrefillCompatibility(info.OriginModelName) {
		return true
	}
	if info.ChannelMeta != nil && model_setting.ModelRequiresPrefillCompatibility(info.UpstreamModelName) {
		return true
	}
	return info.GetFinalRequestRelayFormat() == types.RelayFormatGemini
}

func prefillCompatibilityEnabledForRequest(info *relaycommon.RelayInfo) bool {
	if !isPrefillCompatibilityActive(info) {
		return false
	}
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		return info.RelayMode == relayconstant.RelayModeChatCompletions
	case types.RelayFormatClaude:
		return true
	case types.RelayFormatGemini:
		return info.RelayMode == relayconstant.RelayModeGemini &&
			!strings.Contains(strings.ToLower(info.RequestURLPath), "counttokens")
	case types.RelayFormatOpenAIResponses:
		return info.RelayMode == relayconstant.RelayModeResponses
	default:
		return false
	}
}

func applyFinalPrefillCompatibility(info *relaycommon.RelayInfo, data []byte) ([]byte, error) {
	if !prefillCompatibilityEnabledForRequest(info) {
		return data, nil
	}
	updated, _, err := relaycommon.ApplyPrefillCompatibilityJSON(data, info.GetFinalRequestRelayFormat())
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func preparePassThroughRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, io.Closer, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, nil, err
	}
	info.UpstreamRequestBodySize = storage.Size()
	applyInline := inlinePostSystemEnabledForRequest(info)
	applyPrefill := prefillCompatibilityEnabledForRequest(info)
	if !applyInline && !applyPrefill {
		return common.ReaderOnly(storage), nil, nil
	}

	data, err := storage.Bytes()
	if err != nil {
		return nil, nil, err
	}
	updated := data
	changed := false
	if applyInline {
		var inlineChanged bool
		updated, inlineChanged, err = relaycommon.ApplyInlinePostSystemJSON(updated, info.RelayFormat)
		if err != nil {
			return nil, nil, err
		}
		if inlineChanged {
			changed = true
		}
	}
	if applyPrefill {
		var prefillChanged bool
		updated, prefillChanged, err = relaycommon.ApplyPrefillCompatibilityJSON(updated, info.RelayFormat)
		if err != nil {
			return nil, nil, err
		}
		if prefillChanged {
			changed = true
		}
	}
	if !changed {
		return common.ReaderOnly(storage), nil, nil
	}

	body, size, closer, err := relaycommon.NewOutboundJSONBody(updated)
	if err != nil {
		return nil, nil, err
	}
	info.UpstreamRequestBodySize = size
	return body, closer, nil
}
