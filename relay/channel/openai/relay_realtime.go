package openai

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}

	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs

	// Readers own only socket I/O. One event loop owns the mutable session,
	// the current turn and the totals until both readers have been stopped.
	type incomingFrame struct {
		client bool
		data   []byte
		err    error
	}
	frames := make(chan incomingFrame, 2)
	stop := make(chan struct{})
	var readers sync.WaitGroup
	read := func(conn *websocket.Conn, client bool) {
		defer readers.Done()
		for {
			_, data, err := conn.ReadMessage()
			select {
			case frames <- incomingFrame{client: client, data: data, err: err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}
	readers.Add(2)
	go read(clientConn, true)
	go read(targetConn, false)
	defer func() {
		close(stop)
		_ = targetConn.Close()
		_ = clientConn.Close()
		readers.Wait()
	}()

	var cancelled <-chan struct{}
	if c.Request != nil {
		cancelled = c.Request.Context().Done()
	}
	var turn, pendingInput, total dto.RealtimeUsage
	var counter service.RealtimeTurnCounter
	turnHasProviderResponse := false
	var requests realtimeRequests
	completed := make(map[string]struct{})
	var drainDeadline <-chan time.Time
	var cutoffResponseID string
loop:
	for {
		var frame incomingFrame
		select {
		case <-drainDeadline:
			break loop
		case <-cancelled:
			break loop
		case frame = <-frames:
		}
		if drainDeadline != nil && frame.client {
			continue
		}
		if frame.err != nil {
			if !websocket.IsCloseError(frame.err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				logger.LogError(c, "realtime read: "+frame.err.Error())
			}
			break
		}
		var event dto.RealtimeEvent
		if err := common.Unmarshal(frame.data, &event); err != nil {
			logger.LogError(c, "realtime event: "+err.Error())
			break
		}
		if drainDeadline != nil {
			// Ignore all content after cutoff. Only the interrupted response
			// can replace the local estimate with a provider bill.
			if event.Type != dto.RealtimeEventTypeResponseDone || event.Response == nil ||
				(event.Response.Usage == nil && len(event.Response.Output) == 0) {
				continue
			}
			if cutoffResponseID != "" && event.Response.ID != "" && event.Response.ID != cutoffResponseID {
				continue
			}
		}
		dst := clientConn
		if frame.client {
			dst = targetConn
		} else {
			info.SetFirstResponseTime()
		}
		switch {
		case !frame.client && event.Type == dto.RealtimeEventTypeError:
			requests.rejected(frame.data, turnHasProviderResponse, &turn, &pendingInput)
		case !frame.client && event.Type == dto.RealtimeEventTypeResponseDone:
			id := event.EventId
			if event.Response != nil && event.Response.ID != "" {
				id = event.Response.ID
			}
			if id != "" {
				if _, duplicate := completed[id]; duplicate {
					continue
				}
				completed[id] = struct{}{}
			}
			finished := turn
			turn = dto.RealtimeUsage{}
			requests.advance(&turn, &pendingInput)
			turnHasProviderResponse = false
			if event.Response != nil && event.Response.Usage != nil {
				finished = *event.Response.Usage
			} else {
				text, audio, err := counter.Count(info, event, info.UpstreamModelName)
				if err != nil {
					logger.LogError(c, err.Error())
					break loop
				}
				if event.Response != nil {
					extra := counter.FinalOutput(event.Response.Output, info.UpstreamModelName)
					finished.OutputTokenDetails.TextTokens += extra
					finished.OutputTokens += extra
					finished.TotalTokens += extra
				}
				finished.InputTokenDetails.TextTokens += text
				finished.InputTokenDetails.AudioTokens += audio
				finished.InputTokens += text + audio
				finished.TotalTokens += text + audio
			}
			counter.ResetTurn()
			info.IsFirstRequest = false
			if err := preConsumeUsage(c, info, &finished, &total); err != nil {
				logger.LogError(c, "realtime turn: "+err.Error())
				break loop
			}
		case !frame.client && (event.Type == dto.RealtimeEventTypeSessionUpdated || event.Type == dto.RealtimeEventTypeSessionCreated):
			if session := event.Session; session != nil {
				info.InputAudioFormat = common.GetStringIfEmpty(session.InputAudioFormat, info.InputAudioFormat)
				info.OutputAudioFormat = common.GetStringIfEmpty(session.OutputAudioFormat, info.OutputAudioFormat)
			}
		default:
			// Do not commit audio fractions, input IDs or tools until the
			// client frame has been accepted for forwarding.
			candidate := counter
			text, audio, err := candidate.Count(info, event, info.UpstreamModelName)
			if err != nil {
				logger.LogError(c, err.Error())
				break loop
			}
			next := turn
			isInput := frame.client || event.Type == dto.RealtimeEventConversationItemCreated
			// Inputs sent while the provider is already answering belong to
			// the next response. A final usage report replaces only this turn.
			pipelined := isInput && (turnHasProviderResponse || requests.current != nil)
			if pipelined {
				next = pendingInput
			}
			next.TotalTokens += text + audio
			if isInput {
				next.InputTokens += text + audio
				next.InputTokenDetails.TextTokens += text
				next.InputTokenDetails.AudioTokens += audio
			} else {
				if strings.HasPrefix(event.Type, "response.") || text+audio > 0 {
					turnHasProviderResponse = true
				}
				next.OutputTokens += text + audio
				next.OutputTokenDetails.TextTokens += text
				next.OutputTokenDetails.AudioTokens += audio
			}
			create := frame.client && event.Type == dto.RealtimeEventTypeResponseCreate
			if text+audio > 0 || create {
				estimate := turn
				queued := pendingInput
				if pipelined {
					queued = next
				} else {
					estimate = next
				}
				estimate.TotalTokens += queued.TotalTokens
				estimate.InputTokens += queued.InputTokens
				estimate.InputTokenDetails.TextTokens += queued.InputTokenDetails.TextTokens
				estimate.InputTokenDetails.AudioTokens += queued.InputTokenDetails.AudioTokens
				requests.held.apply(&estimate, 1)
				if create && estimate.TotalTokens == 0 {
					// Check a request to start generation even when no input
					// appeared on this turn. Never add this estimate to usage.
					estimate.InputTokens = max(1, info.GetEstimatePromptTokens())
					estimate.InputTokenDetails.TextTokens = estimate.InputTokens
					estimate.TotalTokens = estimate.InputTokens
				}
				allowed, reserveErr := service.ReserveRealtimeOutput(info, &estimate)
				if reserveErr != nil || !allowed {
					logger.LogWarn(c, "realtime reservation refused")
					_ = clientConn.SetWriteDeadline(time.Now().Add(5 * time.Second))
					_ = helper.WssString(c, clientConn, `{"type":"error","error":{"code":"quota_exceeded","message":"Unable to reserve quota for this response."}}`)
					// A refused input was never sent upstream. Keep delivering
					// the response already in progress, including its final bill.
					if frame.client {
						if turnHasProviderResponse || requests.current != nil {
							continue
						}
						break loop
					}
					counter = candidate
					turn = next
					cutoffResponseID = event.ResponseID
					timer := time.NewTimer(250 * time.Millisecond)
					defer timer.Stop()
					drainDeadline = timer.C
					cancelled = nil
					continue
				}
			}
			counter = candidate
			if pipelined {
				pendingInput = next
			} else {
				turn = next
			}
			if create {
				requests.submitted(event.EventId, text, audio, pipelined, &pendingInput)
			} else if frame.client {
				requests.otherClientCommand()
			}
			if frame.client && event.Type == dto.RealtimeEventTypeSessionUpdate && event.Session != nil && event.Session.Tools != nil {
				info.RealtimeTools = event.Session.Tools
			}
		}
		if drainDeadline != nil {
			break loop
		}
		_ = dst.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if err := helper.WssString(c, dst, string(frame.data)); err != nil {
			logger.LogError(c, "realtime write: "+err.Error())
			break
		}
	}
	if turn.TotalTokens > 0 && (turnHasProviderResponse || turn.OutputTokens > 0) {
		if err := preConsumeUsage(c, info, &turn, &total); err != nil {
			logger.LogError(c, "realtime last turn: "+err.Error())
		}
	}
	return nil, &total
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage) error {
	if usage == nil || totalUsage == nil {
		return fmt.Errorf("invalid usage pointer")
	}

	// Some compatible providers send only the aggregate text counts. Bound
	// all external counters before combining them or computing any charge.
	bill := *usage
	for _, n := range []int{bill.TotalTokens, bill.InputTokens, bill.OutputTokens, bill.InputTokenDetails.TextTokens, bill.InputTokenDetails.AudioTokens, bill.InputTokenDetails.CachedTokens, bill.InputTokenDetails.ImageTokens, bill.OutputTokenDetails.ImageTokens, bill.OutputTokenDetails.TextTokens, bill.OutputTokenDetails.AudioTokens} {
		if n < 0 || n > common.MaxQuota {
			return fmt.Errorf("invalid realtime token count")
		}
	}
	if bill.InputTokenDetails.TextTokens == 0 {
		bill.InputTokenDetails.TextTokens = max(0, bill.InputTokens-bill.InputTokenDetails.AudioTokens-bill.InputTokenDetails.ImageTokens)
	}
	if bill.OutputTokenDetails.TextTokens == 0 {
		bill.OutputTokenDetails.TextTokens = max(0, bill.OutputTokens-bill.OutputTokenDetails.AudioTokens-bill.OutputTokenDetails.ImageTokens)
	}
	bill.InputTokens = max(bill.InputTokens, bill.InputTokenDetails.AudioTokens+bill.InputTokenDetails.TextTokens)
	bill.OutputTokens = max(bill.OutputTokens, bill.OutputTokenDetails.AudioTokens+bill.OutputTokenDetails.TextTokens)
	bill.TotalTokens = max(bill.TotalTokens, bill.InputTokens+bill.OutputTokens)
	if bill.TotalTokens > common.MaxQuota-totalUsage.TotalTokens {
		return fmt.Errorf("realtime session token limit exceeded")
	}
	usage = &bill
	totalUsage.TotalTokens += usage.TotalTokens
	totalUsage.InputTokens += usage.InputTokens
	totalUsage.OutputTokens += usage.OutputTokens
	totalUsage.InputTokenDetails.CachedTokens += usage.InputTokenDetails.CachedTokens
	totalUsage.InputTokenDetails.TextTokens += usage.InputTokenDetails.TextTokens
	totalUsage.InputTokenDetails.AudioTokens += usage.InputTokenDetails.AudioTokens
	totalUsage.OutputTokenDetails.TextTokens += usage.OutputTokenDetails.TextTokens
	totalUsage.OutputTokenDetails.AudioTokens += usage.OutputTokenDetails.AudioTokens

	return service.PreWssConsumeQuota(ctx, info, usage)
}
