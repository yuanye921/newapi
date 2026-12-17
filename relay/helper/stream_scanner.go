package helper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
)

const (
	InitialScannerBufferSize    = 64 << 10  // 64KB (64*1024)
	DefaultMaxScannerBufferSize = 128 << 20 // 64MB (64*1024*1024) default SSE buffer size
	DefaultPingInterval         = 10 * time.Second
	// streamWriteTimeout bounds a single blocked write to a slow client so the
	// unconditional wg.Wait() in cleanup can always finish. Without it, a slow
	// but connected client (full TCP buffer, no server WriteTimeout) could hang
	// the handler forever.
	streamWriteTimeout = 30 * time.Second
)

const streamDiscardClientWritesKey = "stream_discard_client_writes"

type streamClientState struct {
	cancelUpstreamOnGone bool
	discardWrites        atomic.Bool
}

func ShouldDiscardStreamWrite(c *gin.Context) bool {
	return shouldDiscardStreamWrite(c)
}

func shouldDiscardStreamWrite(c *gin.Context) bool {
	if c == nil {
		return false
	}
	value, exists := c.Get(streamDiscardClientWritesKey)
	if !exists {
		return false
	}
	state, ok := value.(*streamClientState)
	if !ok {
		return false
	}
	if state.discardWrites.Load() {
		return true
	}
	if !state.cancelUpstreamOnGone && requestContextDone(c) {
		state.discardWrites.Store(true)
		return true
	}
	return false
}

func getScannerBufferSize() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return DefaultMaxScannerBufferSize
}

func NewStreamScanner(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, InitialScannerBufferSize), getScannerBufferSize())
	return scanner
}

func copyCodexSSEHeaders(c *gin.Context, resp *http.Response) {
	if c == nil || c.Writer == nil || resp == nil {
		return
	}
	// codex
	for _, name := range []string{"X-Reasoning-Included", "X-Codex-Turn-State"} {
		values := resp.Header.Values(name)
		if !service.ShouldCopyUpstreamHeader(c, name, values) {
			continue
		}
		for _, value := range values {
			if value != "" {
				c.Writer.Header().Add(name, value)
			}
		}
	}
}

// ExtendWriteDeadline pushes the connection write deadline forward before each
// stream write. Best-effort: writers that don't support deadlines (e.g.
// httptest recorders) are silently ignored.
func ExtendWriteDeadline(c *gin.Context) {
	if c == nil || c.Writer == nil {
		return
	}
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(streamWriteTimeout))
}

// StreamScannerOption customizes StreamScannerHandler behavior.
type StreamScannerOption func(*streamScannerConfig)

type streamScannerConfig struct {
	isFirstResponse func(data string) bool
}

// WithFirstResponsePredicate delays info.SetFirstResponseTime until a
// non-[DONE] SSE data frame satisfies pred. A nil predicate preserves the
// default behavior of recording the first non-[DONE] data frame.
func WithFirstResponsePredicate(pred func(data string) bool) StreamScannerOption {
	return func(cfg *streamScannerConfig) {
		cfg.isFirstResponse = pred
	}
}

func StreamScannerHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, dataHandler func(data string, sr *StreamResult), opts ...StreamScannerOption) {

	if resp == nil || dataHandler == nil {
		return
	}

	var cfg streamScannerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	// 无条件新建 StreamStatus
	info.StreamStatus = relaycommon.NewStreamStatus()
	cancelUpstreamOnClientGone := info.ShouldCancelUpstreamOnClientGone()
	clientState := &streamClientState{cancelUpstreamOnGone: cancelUpstreamOnClientGone}
	c.Set(streamDiscardClientWritesKey, clientState)

	ctx, cancel := context.WithCancel(context.Background())

	streamingTimeout := time.Duration(constant.StreamingTimeout) * time.Second

	var (
		stopChan    = make(chan bool, 3) // 增加缓冲区避免阻塞
		scanner     = NewStreamScanner(resp.Body)
		ticker      = time.NewTicker(streamingTimeout)
		pingTicker  *time.Ticker
		writeMutex  sync.Mutex     // Mutex to protect concurrent writes
		wg          sync.WaitGroup // 用于等待所有 goroutine 退出
		cleanupOnce sync.Once
		stopOnce    sync.Once
	)

	stop := func() {
		stopOnce.Do(func() {
			close(stopChan)
		})
	}

	generalSettings := operation_setting.GetGeneralSetting()
	pingEnabled := generalSettings.PingIntervalEnabled && !info.DisablePing
	pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
	if pingInterval <= 0 {
		pingInterval = DefaultPingInterval
	}

	if pingEnabled {
		pingTicker = time.NewTicker(pingInterval)
	}

	logger.LogDebug(c, "relay timeout seconds: %d", common.RelayTimeout)
	logger.LogDebug(c, "relay max idle conns: %d", common.RelayMaxIdleConns)
	logger.LogDebug(c, "relay max idle conns per host: %d", common.RelayMaxIdleConnsPerHost)
	logger.LogDebug(c, "streaming timeout seconds: %d", int64(streamingTimeout.Seconds()))
	logger.LogDebug(c, "ping interval seconds: %d", int64(pingInterval.Seconds()))

	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			stop()
			if resp.Body != nil {
				_ = resp.Body.Close()
			}

			ticker.Stop()
			if pingTicker != nil {
				pingTicker.Stop()
			}

			wg.Wait()
		})
	}
	// Ensure gin.Context is not returned to Gin's pool while any stream goroutine can still use it.
	defer cleanup()

	scanner.Split(bufio.ScanLines)
	copyCodexSSEHeaders(c, resp)
	SetEventStreamHeaders(c)

	ctx = context.WithValue(ctx, "stop_chan", stopChan)

	// Handle ping data sending with improved error handling
	if pingEnabled && pingTicker != nil {
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					logger.LogError(c, fmt.Sprintf("ping goroutine panic: %v", r))
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("ping panic: %v", r))
					stop()
				}
				logger.LogDebug(c, "ping goroutine exited")
				wg.Done()
			}()

			// 添加超时保护，防止 goroutine 无限运行
			maxPingDuration := 30 * time.Minute // 最大 ping 持续时间
			pingTimeout := time.NewTimer(maxPingDuration)
			defer pingTimeout.Stop()

			for {
				select {
				case <-pingTicker.C:
					var err error
					func() {
						writeMutex.Lock()
						defer writeMutex.Unlock()
						ExtendWriteDeadline(c)
						err = PingData(c)
					}()
					if err != nil {
						logger.LogError(c, "ping data error: "+err.Error())
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
						return
					}
					logger.LogDebug(c, "ping data sent")
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				case <-c.Request.Context().Done():
					// 监听客户端断开连接
					return
				case <-pingTimeout.C:
					logger.LogError(c, "ping goroutine max duration reached")
					return
				}
			}
		})
	}

	dataChan := make(chan string, 10)
	sr := newStreamResult(info.StreamStatus)
	quotaGuard := service.NewStreamQuotaGuard(info)

	wg.Add(1)
	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				logger.LogError(c, fmt.Sprintf("data handler goroutine panic: %v", r))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("handler panic: %v", r))
			}
			stop()
			wg.Done()
		}()
		for data := range dataChan {
			if quotaGuard != nil {
				allowForward, usageOnlyFrame, awaitTrailingUsage := quotaGuard.InspectFrame(data)
				if !allowForward {
					if usageOnlyFrame != "" {
						// Preserve a genuine Claude stop event, reconstructed from
						// only the stop reason and usage. Never forward rejected text.
						prevDiscard := clientState.discardWrites.Load()
						if awaitTrailingUsage || info.RelayFormat != types.RelayFormatClaude || !strings.Contains(usageOnlyFrame, `"stop_reason"`) {
							clientState.discardWrites.Store(true)
						}
						sr.reset()
						func() {
							writeMutex.Lock()
							defer writeMutex.Unlock()
							dataHandler(usageOnlyFrame, sr)
						}()
						clientState.discardWrites.Store(prevDiscard)
					}
					logger.LogWarn(c, fmt.Sprintf("stream quota cutoff triggered: userId=%d tokenId=%d model=%s estimatedQuota=%d preConsumed=%d",
						info.UserId, info.TokenId, info.OriginModelName, quotaGuard.EstimatedQuota(), info.FinalPreConsumedQuota))
					info.StreamStatus.ForceEndReason(relaycommon.StreamEndReasonQuotaExceeded, nil)
					if info.RelayFormat == types.RelayFormatOpenAIResponses {
						func() {
							writeMutex.Lock()
							defer writeMutex.Unlock()
							ExtendWriteDeadline(c)
							if !shouldDiscardStreamWrite(c) && !requestContextDone(c) {
								event := common.CustomEvent{Data: "event: error\n"}
								if err := event.Render(c.Writer); err == nil {
									event.Data = `data: {"type":"error","error":{"type":"insufficient_quota","code":"quota_exceeded","message":"Stream stopped because account or token quota was exhausted"}}`
									_ = event.Render(c.Writer)
									_ = FlushWriter(c)
								}
							}
						}()
					}
					clientState.discardWrites.Store(true)
					if awaitTrailingUsage {
						trailingBill := ""
						drainTimer := time.NewTimer(250 * time.Millisecond)
						defer drainTimer.Stop()
					drainLoop:
						for {
							select {
							case trailingData, ok := <-dataChan:
								if !ok {
									break drainLoop
								}
								// An in-progress bill is a fallback until the final one arrives.
								if stripped, final := service.ExtractResponsesUsageFrame(trailingData); stripped != "" {
									trailingBill = stripped
									if final {
										break drainLoop
									}
								}
							case <-drainTimer.C:
								break drainLoop
							}
						}
						if trailingBill != "" {
							sr.reset()
							func() {
								writeMutex.Lock()
								defer writeMutex.Unlock()
								dataHandler(trailingBill, sr)
							}()
						}
						info.StreamStatus.ForceEndReason(relaycommon.StreamEndReasonQuotaExceeded, nil)
					}
					return
				}
			}
			sr.reset()
			func() {
				writeMutex.Lock()
				defer writeMutex.Unlock()
				ExtendWriteDeadline(c)
				dataHandler(data, sr)
			}()
			if sr.IsStopped() {
				return
			}
		}
	})

	// Scanner goroutine with improved error handling
	wg.Add(1)
	common.RelayCtxGo(ctx, func() {
		defer func() {
			close(dataChan)
			if r := recover(); r != nil {
				logger.LogError(c, fmt.Sprintf("scanner goroutine panic: %v", r))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("scanner panic: %v", r))
			}
			stop()
			logger.LogDebug(c, "scanner goroutine exited")
			wg.Done()
		}()

		for scanner.Scan() {
			// 检查是否需要停止
			select {
			case <-stopChan:
				return
			case <-ctx.Done():
				return
			default:
			}

			ticker.Reset(streamingTimeout)
			data := scanner.Text()
			logger.LogDebug(c, "stream scanner data: %s", data)

			if len(data) < 6 {
				continue
			}
			if data[:5] != "data:" && data[:6] != "[DONE]" {
				continue
			}
			data = data[5:]
			data = strings.TrimSpace(data)
			if data == "" {
				continue
			}
			if !strings.HasPrefix(data, "[DONE]") {
				if info.IsFirstResponsePending() && (cfg.isFirstResponse == nil || cfg.isFirstResponse(data)) {
					info.SetFirstResponseTime()
				}
				info.ReceivedResponseCount++

				select {
				case dataChan <- data:
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				}
			} else {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				logger.LogDebug(c, "received [DONE], stopping scanner")
				return
			}
		}

		// Closing the upstream body is part of stopping the scanner. Its EOF or
		// read error must not replace the actual stop reason or add a false error.
		if ctx.Err() != nil {
			return
		}
		if err := scanner.Err(); err != nil {
			if err != io.EOF {
				logger.LogError(c, "scanner error: "+err.Error())
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, err)
			}
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	})

	// Token-priced streams stop upstream generation when the client leaves.
	// Per-call streams keep draining and parsing the upstream response for
	// accurate billing, but silently discard writes to the disconnected client.
	clientDone := c.Request.Context().Done()
	for {
		select {
		case <-ticker.C:
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, nil)
		case <-stopChan:
			// EndReason already set by the goroutine that triggered stopChan.
		case <-clientDone:
			clientState.discardWrites.Store(true)
			if cancelUpstreamOnClientGone {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
			} else {
				clientDone = nil
				continue
			}
		}
		break
	}

	cleanup()
	// All stream goroutines have joined. A successfully delivered completion
	// can correct a client cancellation that raced with its callback. Bare EOF,
	// failed writes and protocol errors never qualify.
	if sr.done && !info.HasResponseFailed() &&
		info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone &&
		errors.Is(info.StreamStatus.EndError, context.Canceled) && !info.StreamStatus.HasErrors() {
		info.StreamStatus.EndReason = relaycommon.StreamEndReasonDone
		info.StreamStatus.EndError = nil
	}
	if info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() {
		logger.LogInfo(c, fmt.Sprintf("stream ended: %s", info.StreamStatus.Summary()))
	} else {
		logger.LogError(c, fmt.Sprintf("stream ended: %s, received=%d", info.StreamStatus.Summary(), info.ReceivedResponseCount))
	}
}
