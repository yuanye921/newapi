package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/go-redis/redis/v8"
)

const (
	lowQuotaInFlightTTLSeconds = 600
	streamQuotaCheckByteStep   = 128
	streamQuotaReserveChunk    = 2500
	nonRedisBalanceRefreshTTL  = 500 * time.Millisecond
)

var (
	redisLuaAcquireInFlight = redis.NewScript(`
local now = tonumber(redis.call('TIME')[1])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZSCORE', KEYS[1], ARGV[3]) then
	return 1
end
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[1]) then
	return 0
end
redis.call('ZADD', KEYS[1], now + tonumber(ARGV[2]), ARGV[3])
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
return 1
`)

	inMemoryInFlightMu    sync.Mutex
	inMemoryInFlightSlots = make(map[string]int)
)

func acquireSingleInFlightSlot(slotKey string, maxConcurrency int) (func(), bool) {
	// Every accepted request counts locally for its entire lifetime, even
	// across an outage, a cache restart or expiry of its distributed lease.
	inMemoryInFlightMu.Lock()
	if inMemoryInFlightSlots[slotKey] >= maxConcurrency {
		inMemoryInFlightMu.Unlock()
		return nil, false
	}
	inMemoryInFlightSlots[slotKey]++
	inMemoryInFlightMu.Unlock()

	releaseLocal := func() {
		inMemoryInFlightMu.Lock()
		defer inMemoryInFlightMu.Unlock()
		inMemoryInFlightSlots[slotKey]--
		if inMemoryInFlightSlots[slotKey] == 0 {
			delete(inMemoryInFlightSlots, slotKey)
		}
	}
	var releaseRemote func()
	if client := common.RDB; common.RedisEnabled && client != nil {
		key, lease := slotKey+":leases", common.GetUUID()
		res, err := redisLuaAcquireInFlight.Run(context.Background(), client, []string{key},
			maxConcurrency, lowQuotaInFlightTTLSeconds, lease).Int64()
		if err == nil {
			if res == 0 {
				releaseLocal()
				return nil, false
			}
			releaseRemote = func() {
				_ = client.ZRem(context.Background(), key, lease).Err()
			}
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			defer releaseLocal()
			if releaseRemote != nil {
				releaseRemote()
			}
		})
	}, true
}

// AcquireLowQuotaConcurrencySlot restricts concurrent in-flight requests for users or tokens
// whose remaining balance is below LowQuotaConcurrencyThreshold, preventing tail-balance
// concurrency bursts from overdrafting. High-balance users are unaffected.
func AcquireLowQuotaConcurrencySlot(relayInfo *relaycommon.RelayInfo) (func(), *types.NewAPIError) {
	noop := func() {}
	if relayInfo == nil || relayInfo.IsPlayground || relayInfo.IsChannelTest || relayInfo.PriceData.FreeModel {
		return noop, nil
	}

	qs := operation_setting.GetQuotaSetting()
	if qs.LowQuotaConcurrencyThreshold <= 0 || qs.LowQuotaMaxConcurrency <= 0 {
		return noop, nil
	}

	needUserGuard := false
	if relayInfo.UserId > 0 {
		if userQuota, err := model.GetUserQuota(relayInfo.UserId, false); err == nil && userQuota < qs.LowQuotaConcurrencyThreshold {
			needUserGuard = true
		}
	}

	needTokenGuard := false
	if !relayInfo.TokenUnlimited && relayInfo.TokenId > 0 && relayInfo.TokenKey != "" {
		if token, err := model.GetTokenByKey(relayInfo.TokenKey, false); err == nil && token != nil && !token.UnlimitedQuota && token.RemainQuota < qs.LowQuotaConcurrencyThreshold {
			needTokenGuard = true
		}
	}

	if !needUserGuard && !needTokenGuard {
		return noop, nil
	}

	var releases []func()
	rollback := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}

	limitErr := func() *types.NewAPIError {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("当前账户或令牌余额较低，已触发低余额并发保护（最多同时进行 %d 个请求），请等待当前请求完成或充值后重试", qs.LowQuotaMaxConcurrency),
			types.ErrorCodeLowQuotaConcurrencyLimit,
			http.StatusTooManyRequests,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
		)
	}

	if needUserGuard {
		rel, ok := acquireSingleInFlightSlot(fmt.Sprintf("low_quota_inflight:user:%d", relayInfo.UserId), qs.LowQuotaMaxConcurrency)
		if !ok {
			return noop, limitErr()
		}
		releases = append(releases, rel)
	}

	if needTokenGuard {
		rel, ok := acquireSingleInFlightSlot(fmt.Sprintf("low_quota_inflight:token:%d", relayInfo.TokenId), qs.LowQuotaMaxConcurrency)
		if !ok {
			rollback()
			return noop, limitErr()
		}
		releases = append(releases, rel)
	}

	var releaseOnce sync.Once
	return func() {
		releaseOnce.Do(rollback)
	}, nil
}

// StreamQuotaGuard monitors real-time output tokens on pay-as-you-go SSE streams
// and cuts off streaming once projected post-settlement debt would exceed MaxOverdraftQuota.
type StreamQuotaGuard struct {
	info               *relaycommon.RelayInfo
	modelName          string
	promptTokens       int
	completionRatio    float64
	pendingText        strings.Builder
	deliveredSlots     ResponsesDeliveredTextTracker
	countedTokens      int
	reportedTokens     int
	exhausted          bool
	lastEstimatedQuota int

	cachedUserRemain  int
	hasUserRemain     bool
	cachedTokenRemain int
	hasTokenRemain    bool
	lastBalanceReadAt time.Time
}

type deliveredOutputSlot struct {
	outputIndex  int
	hasOutputIdx bool
	itemID       string
	slotKind     string
	contentIndex int
	text         strings.Builder
}

type responsesSlotDelta struct {
	hasOutputIdx bool
	outputIndex  int
	itemID       string
	slotKind     string
	contentIndex int
	text         string
}

func NewStreamQuotaGuard(info *relaycommon.RelayInfo) *StreamQuotaGuard {
	if info == nil || !info.IsStream || (info.IsPlayground && info.BillingSource != BillingSourceSubscription) || info.IsChannelTest {
		return nil
	}
	if info.PriceData.FreeModel || info.PriceData.UsePrice || info.PriceData.GroupRatioInfo.GroupRatio == 0 {
		return nil
	}
	if !operation_setting.GetQuotaSetting().EnableStreamQuotaCutoff {
		return nil
	}

	modelName := info.OriginModelName
	if info.ChannelMeta != nil && info.UpstreamModelName != "" {
		modelName = info.UpstreamModelName
	}
	compRatio := info.PriceData.CompletionRatio
	if compRatio <= 0 {
		compRatio = ratio_setting.GetCompletionRatio(info.OriginModelName)
	}
	if compRatio <= 0 {
		compRatio = 1.0
	}

	return &StreamQuotaGuard{
		info:            info,
		modelName:       modelName,
		promptTokens:    info.GetEstimatePromptTokens(),
		completionRatio: compRatio,
	}
}

func (g *StreamQuotaGuard) EstimatedQuota() int {
	if g == nil {
		return 0
	}
	return g.lastEstimatedQuota
}

// AllowContinue inspects a non-[DONE] SSE data frame and returns false if streaming
// must stop immediately because the projected balance breached -MaxOverdraftQuota.
func (g *StreamQuotaGuard) AllowContinue(data string) bool {
	var frame sseTerminalFrameProbe
	if strings.Contains(data, "response.") && common.UnmarshalJsonStr(data, &frame) == nil {
		return g.allowDelta(data, frame.slotDelta())
	}
	return g.allowDelta(data, nil)
}

func (g *StreamQuotaGuard) allowDelta(data string, slotDelta *responsesSlotDelta) bool {
	if g == nil || data == "" || !operation_setting.GetQuotaSetting().EnableStreamQuotaCutoff {
		return true
	}

	if g.exhausted {
		return false
	}
	before := g.pendingText.Len()
	if slotDelta != nil {
		g.pendingText.WriteString(slotDelta.text)
	} else {
		extractSSEDeltaText(&g.pendingText, data)
	}
	reported := extractSSEReportedOutputTokens(data)
	if before == g.pendingText.Len() && reported <= g.reportedTokens {
		return true
	}
	if !g.authorizeOutput(reported, true) {
		return false
	}
	if slotDelta != nil {
		g.appendDeliveredSlotDelta(*slotDelta)
	}
	return true
}

// Price even a one-character delta before forwarding it. Keep the short suffix
// together for tokenization so a word split over multiple frames is not charged
// once per fragment. The byte threshold only controls when to seal the suffix.
func (g *StreamQuotaGuard) authorizeOutput(reported int, incremental bool) (allowed bool) {
	if g.exhausted {
		return false
	}
	defer func() { g.exhausted = !allowed }()
	g.reportedTokens = max(g.reportedTokens, reported)
	tokens := g.countedTokens
	if g.pendingText.Len() > 0 {
		chunk := g.pendingText.String()
		n := CountTextToken(chunk, g.modelName)
		if n <= 0 {
			n = (len(chunk) + 3) / 4
		}
		tokens += n
		if !incremental || len(chunk) >= streamQuotaCheckByteStep {
			g.countedTokens = tokens
			g.pendingText.Reset()
		}
	}
	// Reported counts include invisible reasoning. Start future local deltas
	// at that cumulative total, including any tokens not present in text.
	if reported > tokens {
		g.countedTokens = reported
		g.pendingText.Reset()
	}
	completionTokens := max(tokens, g.reportedTokens)
	if completionTokens <= 0 {
		return true
	}
	estimatedQuota := g.estimateTotalQuota(completionTokens)
	g.lastEstimatedQuota = estimatedQuota

	var currentReserved int
	if session, ok := g.info.Billing.(*BillingSession); ok {
		currentReserved = session.streamReservation()
	} else {
		currentReserved = g.info.FinalPreConsumedQuota
	}
	unbilledDelta := estimatedQuota - currentReserved
	if unbilledDelta <= 0 {
		return true
	}

	maxOverdraft := operation_setting.GetQuotaSetting().MaxOverdraftQuota
	if maxOverdraft < 0 {
		maxOverdraft = 0
	}

	if streamReserver, ok := g.info.Billing.(interface {
		ReserveStreamQuota(targetQuota int, maxOverdraft int) (bool, error)
	}); ok {
		roundedTarget := currentReserved + ((unbilledDelta+streamQuotaReserveChunk-1)/streamQuotaReserveChunk)*streamQuotaReserveChunk
		if incremental && roundedTarget > estimatedQuota && roundedTarget <= common.MaxQuota {
			ok, err := streamReserver.ReserveStreamQuota(roundedTarget, maxOverdraft)
			if err != nil {
				return false
			}
			if ok {
				return true
			}
		}
		ok, err := streamReserver.ReserveStreamQuota(estimatedQuota, maxOverdraft)
		return err == nil && ok
	}

	if g.info.BillingSource == BillingSourceSubscription {
		// Without a session there is no way to reserve a shared subscription.
		return false
	}
	g.refreshRemainingBalances()
	if g.info.UserId > 0 && (!g.hasUserRemain || g.cachedUserRemain-unbilledDelta < -maxOverdraft) {
		return false
	}
	if !g.info.TokenUnlimited && g.info.TokenKey != "" && (!g.hasTokenRemain || g.cachedTokenRemain-unbilledDelta < -maxOverdraft) {
		return false
	}
	return true
}

func (g *StreamQuotaGuard) estimateTotalQuota(completionTokens int) int {
	if snap := g.info.TieredBillingSnapshot; snap != nil && snap.ExprString != "" {
		var reqInput billingexpr.RequestInput
		if g.info.BillingRequestInput != nil {
			reqInput = *g.info.BillingRequestInput
		}
		rawCost, _, err := billingexpr.RunExprWithRequest(snap.ExprString, billingexpr.TokenParams{
			P:   float64(g.promptTokens),
			C:   float64(completionTokens),
			Len: float64(g.promptTokens),
		}, reqInput)
		if err == nil {
			quotaUnit := snap.QuotaPerUnit
			if quotaUnit <= 0 {
				quotaUnit = common.QuotaPerUnit
			}
			return common.QuotaRound(rawCost / 1_000_000 * quotaUnit * g.info.PriceData.GroupRatioInfo.GroupRatio)
		}
	}

	ratio := g.info.PriceData.ModelRatio * g.info.PriceData.GroupRatioInfo.GroupRatio
	weightedTokens := float64(g.promptTokens) + float64(completionTokens)*g.completionRatio
	return common.QuotaFromFloat(weightedTokens * ratio)
}

func (g *StreamQuotaGuard) refreshRemainingBalances() {
	now := time.Now()
	if !common.RedisEnabled && !g.lastBalanceReadAt.IsZero() && now.Sub(g.lastBalanceReadAt) < nonRedisBalanceRefreshTTL {
		return
	}
	g.lastBalanceReadAt = now
	g.hasUserRemain, g.hasTokenRemain = false, false

	if g.info.UserId > 0 {
		if userQuota, err := model.GetUserQuota(g.info.UserId, false); err == nil {
			g.cachedUserRemain = userQuota
			g.hasUserRemain = true
		}
	}
	if !g.info.TokenUnlimited && g.info.TokenKey != "" {
		if token, err := model.GetTokenByKey(g.info.TokenKey, false); err == nil && token != nil && !token.UnlimitedQuota {
			g.cachedTokenRemain = token.RemainQuota
			g.hasTokenRemain = true
		}
	}
}

var sseDeltaFieldKeys = []string{
	`"content"`,
	`"reasoning_content"`,
	`"reasoning"`,
	`"arguments"`,
	`"args"`,
	`"text"`,
	`"thinking"`,
	`"partial_json"`,
	`"delta"`,
}

func isSSECompositeArgKey(key string, data string) bool {
	switch key {
	case `"args"`, `"arguments"`:
		return true
	case `"input"`:
		return strings.Contains(data, `"tool_use"`) || strings.Contains(data, `"function_call"`) || strings.Contains(data, `"functionCall"`)
	default:
		return false
	}
}

func appendJSONComposite(dst *strings.Builder, s string, start int) int {
	open := s[start]
	closeCh := byte('}')
	if open == '[' {
		closeCh = ']'
	}
	depth := 0
	inStr := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if ch == '\\' {
				i++
				continue
			}
			if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case open:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				if i+1 > start+2 {
					dst.WriteString(s[start : i+1])
				}
				return i + 1
			}
		}
	}
	return len(s)
}

func sseFieldValueStart(data string, pos int) int {
	for pos < len(data) && strings.ContainsRune(" \t\r\n", rune(data[pos])) {
		pos++
	}
	if pos == len(data) || data[pos] != ':' {
		return -1
	}
	pos++
	for pos < len(data) && strings.ContainsRune(" \t\r\n", rune(data[pos])) {
		pos++
	}
	return pos
}

func extractSSEDeltaText(dst *strings.Builder, data string) {
	// Structured arguments can contain fields named "text" or "content".
	// Count the serialized object once, without scanning its children again.
	if strings.Contains(data, `"functionCall"`) && strings.Contains(data, `"candidates"`) {
		var event struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
						Call *struct {
							Args json.RawMessage `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if common.UnmarshalJsonStr(data, &event) == nil && len(event.Candidates) > 0 {
			for _, candidate := range event.Candidates {
				for _, part := range candidate.Content.Parts {
					dst.WriteString(part.Text)
					if part.Call != nil && len(part.Call.Args) > 0 {
						args := common.JsonRawMessageToString(part.Call.Args)
						if args != "{}" && args != "[]" && args != "null" {
							dst.WriteString(args)
						}
					}
				}
			}
			return
		}
	}

	// Skip non-delta summary frames in OpenAI Responses API that echo full message text at completion.
	if strings.Contains(data, `"type":"response.`) && !strings.Contains(data, `.delta"`) {
		return
	}

	keys := sseDeltaFieldKeys
	if strings.Contains(data, `"tool_use"`) {
		keys = append(keys[:len(keys):len(keys)], `"input"`)
	}
	for _, key := range keys {
		searchFrom := 0
		for searchFrom < len(data) {
			idx := strings.Index(data[searchFrom:], key)
			if idx < 0 {
				break
			}
			searchFrom += idx + len(key)
			pos := sseFieldValueStart(data, searchFrom)
			if pos < 0 || pos >= len(data) {
				continue
			}
			if data[pos] == '"' {
				nextPos := appendUnescapedJSONString(dst, data, pos+1)
				if nextPos <= pos {
					break
				}
				searchFrom = nextPos
				continue
			}
			if (data[pos] == '{' || data[pos] == '[') && isSSECompositeArgKey(key, data) {
				nextPos := appendJSONComposite(dst, data, pos)
				if nextPos <= pos {
					break
				}
				searchFrom = nextPos
			}
		}
	}
}

func appendUnescapedJSONString(dst *strings.Builder, s string, start int) int {
	i := start
	for i < len(s) {
		ch := s[i]
		if ch == '"' {
			return i + 1
		}
		if ch != '\\' {
			dst.WriteByte(ch)
			i++
			continue
		}
		i++
		if i >= len(s) {
			break
		}
		esc := s[i]
		switch esc {
		case '"', '\\', '/':
			dst.WriteByte(esc)
			i++
		case 'n':
			dst.WriteByte('\n')
			i++
		case 'r':
			dst.WriteByte('\r')
			i++
		case 't':
			dst.WriteByte('\t')
			i++
		case 'u':
			if i+4 < len(s) {
				if v, err := strconv.ParseUint(s[i+1:i+5], 16, 32); err == nil {
					var buf [utf8.UTFMax]byte
					n := utf8.EncodeRune(buf[:], rune(v))
					dst.Write(buf[:n])
					i += 5
					continue
				}
			}
			i++
		default:
			dst.WriteByte(esc)
			i++
		}
	}
	return len(s)
}

func extractSSEReportedOutputTokens(data string) int {
	if !strings.Contains(data, `"usage"`) && !strings.Contains(data, `"usageMetadata"`) {
		return 0
	}
	type usageCounts struct {
		Output     int `json:"output_tokens"`
		Completion int `json:"completion_tokens"`
	}
	var frame struct {
		Usage    usageCounts `json:"usage"`
		Response struct {
			Usage usageCounts `json:"usage"`
		} `json:"response"`
		Metadata struct {
			Candidates int `json:"candidatesTokenCount"`
			Thoughts   int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if common.UnmarshalJsonStr(data, &frame) != nil {
		return 0
	}
	// Read totals only from billing fields. The same names can appear as
	// ordinary keys inside a tool's arguments.
	gemini := common.QuotaFromFloat(float64(max(0, frame.Metadata.Candidates)) + float64(max(0, frame.Metadata.Thoughts)))
	return min(common.MaxQuota, max(gemini, frame.Usage.Output, frame.Usage.Completion, frame.Response.Usage.Output, frame.Response.Usage.Completion))
}

type sseResponsesOutputItem struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Arguments json.RawMessage `json:"arguments"`
	Input     json.RawMessage `json:"input"`
	Code      json.RawMessage `json:"code"`
	Content   []struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		Refusal    string `json:"refusal"`
		Transcript string `json:"transcript"`
	} `json:"content"`
	Summary []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"summary"`
}

type sseTerminalFrameProbe struct {
	Type         string          `json:"type"`
	ItemID       string          `json:"item_id"`
	OutputIndex  *int            `json:"output_index"`
	ContentIndex *int            `json:"content_index"`
	SummaryIndex *int            `json:"summary_index"`
	Text         string          `json:"text"`
	Refusal      string          `json:"refusal"`
	Transcript   string          `json:"transcript"`
	Arguments    json.RawMessage `json:"arguments"`
	Input        json.RawMessage `json:"input"`
	Code         json.RawMessage `json:"code"`
	Delta        json.RawMessage `json:"delta"`
	Choices      []any           `json:"choices"`
	Usage        any             `json:"usage"`
	Part         *struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		Refusal    string `json:"refusal"`
		Transcript string `json:"transcript"`
	} `json:"part"`
	Item     *sseResponsesOutputItem `json:"item"`
	Response *struct {
		Output []sseResponsesOutputItem `json:"output"`
	} `json:"response"`
}

func (frame *sseTerminalFrameProbe) slotDelta() *responsesSlotDelta {
	var text string
	if len(frame.Delta) == 0 || frame.Delta[0] != '"' || common.Unmarshal(frame.Delta, &text) != nil || text == "" {
		return nil
	}
	slotKind := ""
	switch frame.Type {
	case "response.output_text.delta", "response.text.delta":
		slotKind = "output_text"
	case "response.reasoning_summary_text.delta":
		slotKind = "reasoning_summary_text"
	case "response.reasoning_text.delta":
		slotKind = "reasoning_text"
	case "response.refusal.delta":
		slotKind = "refusal"
	case "response.audio_transcript.delta", "response.output_audio_transcript.delta":
		slotKind = "audio_transcript"
	case "response.function_call_arguments.delta",
		"response.mcp_call_arguments.delta",
		"response.custom_tool_call_input.delta",
		"response.code_interpreter_call_code.delta":
		slotKind = "arguments"
	default:
		return nil
	}
	outIdx := 0
	hasOutIdx := false
	if frame.OutputIndex != nil {
		outIdx = *frame.OutputIndex
		hasOutIdx = true
	}
	contentIdx := 0
	if slotKind != "arguments" && frame.ContentIndex != nil {
		contentIdx = *frame.ContentIndex
	}
	if slotKind == "reasoning_summary_text" && frame.SummaryIndex != nil {
		contentIdx = *frame.SummaryIndex
	}
	return &responsesSlotDelta{
		hasOutputIdx: hasOutIdx,
		outputIndex:  outIdx,
		itemID:       frame.ItemID,
		slotKind:     slotKind,
		contentIndex: contentIdx,
		text:         text,
	}
}

func (t *ResponsesDeliveredTextTracker) findOrBindSlot(hasOutIdx bool, outIdx int, itemID string, slotKind string, contentIdx int, create bool) *deliveredOutputSlot {
	effInIdx := 0
	if hasOutIdx {
		effInIdx = outIdx
	}
	for _, s := range t.slots {
		if s.slotKind != slotKind || s.contentIndex != contentIdx {
			continue
		}
		if s.itemID != "" && itemID != "" {
			if s.itemID != itemID {
				continue
			}
			if s.hasOutputIdx && hasOutIdx && s.outputIndex != outIdx {
				continue
			}
		} else {
			effSlotIdx := 0
			if s.hasOutputIdx {
				effSlotIdx = s.outputIndex
			}
			if effSlotIdx != effInIdx {
				continue
			}
		}
		if create {
			if s.itemID == "" && itemID != "" {
				s.itemID = itemID
			}
			if !s.hasOutputIdx && hasOutIdx {
				s.outputIndex = outIdx
				s.hasOutputIdx = true
			}
		}
		return s
	}
	if !create {
		return nil
	}
	slot := &deliveredOutputSlot{
		outputIndex:  outIdx,
		hasOutputIdx: hasOutIdx,
		itemID:       itemID,
		slotKind:     slotKind,
		contentIndex: contentIdx,
	}
	t.slots = append(t.slots, slot)
	return slot
}

func (g *StreamQuotaGuard) appendDeliveredSlotDelta(d responsesSlotDelta) {
	if d.text == "" {
		return
	}
	slot := g.deliveredSlots.findOrBindSlot(d.hasOutputIdx, d.outputIndex, d.itemID, d.slotKind, d.contentIndex, true)
	slot.text.WriteString(d.text)
}

func responseTextKind(kind string) string {
	switch kind {
	case "reasoning_text":
		return "reasoning_text"
	case "summary_text", "reasoning_summary_text":
		return "reasoning_summary_text"
	default:
		return "output_text"
	}
}

func appendOutputItemCandidates(dst *[]responsesSlotDelta, hasOutIdx bool, outIdx int, fallbackItemID string, item sseResponsesOutputItem) {
	itemID := item.ID
	if itemID == "" {
		itemID = fallbackItemID
	}
	add := func(kind string, index int, text string) {
		if text != "" {
			*dst = append(*dst, responsesSlotDelta{
				hasOutputIdx: hasOutIdx, outputIndex: outIdx, itemID: itemID,
				slotKind: kind, contentIndex: index, text: text,
			})
		}
	}
	for _, raw := range []json.RawMessage{item.Arguments, item.Input, item.Code} {
		if text := common.JsonRawMessageToString(raw); text != "" {
			add("arguments", 0, text)
			break
		}
	}
	if len(item.Content) == 0 {
		add(responseTextKind(item.Type), 0, item.Text)
	}
	for i, c := range item.Content {
		add(responseTextKind(c.Type), i, c.Text)
		add("refusal", i, c.Refusal)
		add("audio_transcript", i, c.Transcript)
	}
	for i, part := range item.Summary {
		add("reasoning_summary_text", i, part.Text)
	}
}

func isResponsesTerminal(kind string) bool {
	switch kind {
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		return true
	}
	return false
}

// A non-nil slice denotes a snapshot, even when it only carries final usage.
// Both the pre-send guard and the early-EOF estimator use the same slot identities.
func (p *sseTerminalFrameProbe) outputCandidates() []responsesSlotDelta {
	outIdx, contentIdx := 0, 0
	if p.OutputIndex != nil {
		outIdx = *p.OutputIndex
	}
	if p.ContentIndex != nil {
		contentIdx = *p.ContentIndex
	}
	if p.SummaryIndex != nil && strings.HasPrefix(p.Type, "response.reasoning_summary_") {
		contentIdx = *p.SummaryIndex
	}
	candidates := []responsesSlotDelta{}
	add := func(kind string, text string) {
		if text != "" {
			candidates = append(candidates, responsesSlotDelta{
				hasOutputIdx: p.OutputIndex != nil, outputIndex: outIdx, itemID: p.ItemID,
				slotKind: kind, contentIndex: contentIdx, text: text,
			})
		}
	}
	switch p.Type {
	case "response.output_text.done", "response.text.done":
		add("output_text", p.Text)
	case "response.reasoning_summary_text.done":
		add("reasoning_summary_text", p.Text)
	case "response.reasoning_text.done":
		add("reasoning_text", p.Text)
	case "response.refusal.done":
		add("refusal", p.Refusal)
	case "response.audio_transcript.done", "response.output_audio_transcript.done":
		add("audio_transcript", p.Transcript)
	case "response.function_call_arguments.done", "response.mcp_call_arguments.done",
		"response.custom_tool_call_input.done", "response.code_interpreter_call_code.done":
		contentIdx = 0
		raw := p.Arguments
		if p.Type == "response.custom_tool_call_input.done" {
			raw = p.Input
		} else if p.Type == "response.code_interpreter_call_code.done" {
			raw = p.Code
		}
		add("arguments", common.JsonRawMessageToString(raw))
	case "response.content_part.added", "response.content_part.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		if p.Part != nil {
			kind := responseTextKind(p.Part.Type)
			if strings.HasPrefix(p.Type, "response.reasoning_summary_part.") {
				kind = "reasoning_summary_text"
			}
			add(kind, p.Part.Text)
			add("refusal", p.Part.Refusal)
			add("audio_transcript", p.Part.Transcript)
		}
	case "response.output_item.added", "response.output_item.done":
		if p.Item != nil {
			appendOutputItemCandidates(&candidates, p.OutputIndex != nil, outIdx, p.ItemID, *p.Item)
		}
	default:
		if !isResponsesTerminal(p.Type) {
			return nil
		}
		if p.Response != nil {
			for i, item := range p.Response.Output {
				appendOutputItemCandidates(&candidates, true, i, "", item)
			}
		}
	}
	return candidates
}

func (g *StreamQuotaGuard) inspectCandidateSlots(candidates []responsesSlotDelta, rawFrame string, terminal bool) bool {
	var unstreamed strings.Builder
	var updates []responsesSlotDelta
	hadNewContent := false

	for _, cand := range candidates {
		if cand.text == "" {
			continue
		}
		slot := g.deliveredSlots.findOrBindSlot(cand.hasOutputIdx, cand.outputIndex, cand.itemID, cand.slotKind, cand.contentIndex, false)
		delivered := ""
		if slot != nil {
			delivered = slot.text.String()
		}
		if cand.text == delivered || (delivered != "" && strings.HasPrefix(delivered, cand.text)) {
			continue
		}
		hadNewContent = true
		if delivered != "" && strings.HasPrefix(cand.text, delivered) {
			unstreamed.WriteString(cand.text[len(delivered):])
		} else {
			unstreamed.WriteString(cand.text)
		}
		updates = append(updates, cand)
	}

	if !hadNewContent {
		reported := extractSSEReportedOutputTokens(rawFrame)
		if reported <= g.reportedTokens {
			return true
		}
		// A true terminal echo has no new output. Keep its completion event
		// and exact bill even if the final charge has to be capped.
		return g.authorizeOutput(reported, false) || terminal
	}
	if !g.checkExtraOutputAndReportedUsage(unstreamed.String(), rawFrame) {
		return false
	}
	for _, upd := range updates {
		slot := g.deliveredSlots.findOrBindSlot(upd.hasOutputIdx, upd.outputIndex, upd.itemID, upd.slotKind, upd.contentIndex, true)
		slot.text.Reset()
		slot.text.WriteString(upd.text)
	}
	return true
}

// InspectFrame evaluates an incoming SSE frame before it is written to the client.
// Returns (allowForward, usageOnlyFrame, awaitTrailingUsage).
func (g *StreamQuotaGuard) InspectFrame(data string) (bool, string, bool) {
	if g == nil || data == "" {
		return true, "", false
	}
	if g.exhausted {
		usage, final := ExtractResponsesUsageFrame(data)
		return false, usage, !final
	}
	if !strings.Contains(data, "response.") &&
		!strings.Contains(data, "error") &&
		!strings.Contains(data, "message_") &&
		!strings.Contains(data, "usage") {
		if g.AllowContinue(data) {
			return true, "", false
		}
		return false, "", true
	}

	var probe sseTerminalFrameProbe
	if err := common.UnmarshalJsonStr(data, &probe); err != nil {
		if g.AllowContinue(data) {
			return true, "", false
		}
		usage, final := ExtractResponsesUsageFrame(data)
		return false, usage, !final
	}

	// A running bill must occupy the same budget as text already delivered
	// on other streams. A final bill is still needed for settlement.
	if candidates := probe.outputCandidates(); candidates != nil {
		if g.inspectCandidateSlots(candidates, data, isResponsesTerminal(probe.Type)) {
			return true, "", false
		}
		return false, ExtractStrippedResponsesUsageFrame(data), !isResponsesTerminal(probe.Type)
	}
	switch probe.Type {
	case "response.error", "error", "message_stop":
		return true, "", false
	case "message_delta", "":
		if probe.Usage == nil || len(probe.Choices) != 0 {
			break
		}
		var sb strings.Builder
		extractSSEDeltaText(&sb, data)
		if sb.Len() != 0 {
			break
		}
		if g.authorizeOutput(extractSSEReportedOutputTokens(data), false) {
			return true, "", false
		}
		bill, terminal := ExtractResponsesUsageFrame(data)
		return false, bill, probe.Type != "message_delta" || !terminal
	}

	if g.allowDelta(data, probe.slotDelta()) {
		return true, "", false
	}
	usage, final := ExtractResponsesUsageFrame(data)
	return false, usage, !final
}

func (g *StreamQuotaGuard) checkExtraOutputAndReportedUsage(extraText string, rawFrame string) bool {
	if !operation_setting.GetQuotaSetting().EnableStreamQuotaCutoff {
		return true
	}
	g.pendingText.WriteString(extraText)
	return g.authorizeOutput(extractSSEReportedOutputTokens(rawFrame), false)
}

func ExtractStrippedResponsesUsageFrame(data string) string {
	frame, _ := ExtractResponsesUsageFrame(data)
	return frame
}

// ExtractResponsesUsageFrame strips all output, including text and tool calls,
// before passing a rejected frame to the provider's normal usage parser.
func ExtractResponsesUsageFrame(data string) (string, bool) {
	var event struct {
		Type          string          `json:"type"`
		Usage         json.RawMessage `json:"usage"`
		UsageMetadata json.RawMessage `json:"usageMetadata"`
		Delta         json.RawMessage `json:"delta"`
		Candidates    []struct {
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback *struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Response struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"response"`
	}
	if common.UnmarshalJsonStr(data, &event) != nil {
		return "", false
	}
	if strings.HasPrefix(event.Type, "response.") && (len(event.Response.Usage) == 0 || string(event.Response.Usage) == "null") {
		event.Response.Usage = event.Usage
	}
	if len(event.Response.Usage) > 0 && string(event.Response.Usage) != "null" {
		encoded, err := common.Marshal(map[string]any{"type": "response.incomplete", "response": map[string]any{"usage": event.Response.Usage}})
		if err != nil {
			return "", false
		}
		return string(encoded), isResponsesTerminal(event.Type)
	}
	if len(event.UsageMetadata) > 0 && string(event.UsageMetadata) != "null" {
		final := event.PromptFeedback != nil && event.PromptFeedback.BlockReason != ""
		for _, cand := range event.Candidates {
			if cand.FinishReason != "" {
				final = true
				break
			}
		}
		encoded, err := common.Marshal(map[string]any{
			"candidates":    []any{},
			"usageMetadata": event.UsageMetadata,
		})
		if err != nil {
			return "", false
		}
		return string(encoded), final
	}
	if len(event.Usage) == 0 || string(event.Usage) == "null" {
		return "", false
	}
	var bill map[string]any
	final := true
	switch event.Type {
	case "":
		bill = map[string]any{"choices": []any{}, "usage": event.Usage}
	case "message_delta":
		var delta struct {
			StopReason string `json:"stop_reason"`
		}
		final = false
		if common.Unmarshal(event.Delta, &delta) == nil {
			switch delta.StopReason {
			case "end_turn", "max_tokens", "tool_use", "pause_turn", "stop_sequence", "refusal":
				final = true
			}
		}
		stop := map[string]any{}
		if final {
			stop["stop_reason"] = delta.StopReason
		}
		bill = map[string]any{"type": "message_delta", "delta": stop, "usage": event.Usage}
	default:
		return "", false
	}
	encoded, err := common.Marshal(bill)
	if err != nil {
		return "", false
	}
	return string(encoded), final
}

// ResponsesDeliveredTextTracker accumulates approved, per-slot deduplicated output and tool-argument text
// across Responses API delta, .done, and terminal events for accurate local token estimation on early EOF.
type ResponsesDeliveredTextTracker struct {
	slots []*deliveredOutputSlot
}

func NewResponsesDeliveredTextTracker() *ResponsesDeliveredTextTracker {
	return &ResponsesDeliveredTextTracker{}
}

func (t *ResponsesDeliveredTextTracker) RecordForwardedFrame(data string) bool {
	var probe sseTerminalFrameProbe
	if t == nil || data == "" || common.UnmarshalJsonStr(data, &probe) != nil {
		return false
	}
	if d := probe.slotDelta(); d != nil {
		slot := t.findOrBindSlot(d.hasOutputIdx, d.outputIndex, d.itemID, d.slotKind, d.contentIndex, true)
		slot.text.WriteString(d.text)
		return strings.TrimSpace(d.text) != ""
	}
	candidates := probe.outputCandidates()
	meaningful := false
	for _, cand := range candidates {
		if cand.text == "" {
			continue
		}
		if strings.TrimSpace(cand.text) != "" {
			meaningful = true
		}
		slot := t.findOrBindSlot(cand.hasOutputIdx, cand.outputIndex, cand.itemID, cand.slotKind, cand.contentIndex, true)
		cur := slot.text.String()
		if !strings.HasPrefix(cur, cand.text) {
			slot.text.Reset()
			slot.text.WriteString(cand.text)
		}
	}
	return meaningful
}

func (t *ResponsesDeliveredTextTracker) Text() string {
	if t == nil || len(t.slots) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, s := range t.slots {
		sb.WriteString(s.text.String())
	}
	return sb.String()
}
