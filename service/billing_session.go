package service

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// BillingSession — 统一计费会话
// ---------------------------------------------------------------------------

// BillingSession 封装单次请求的预扣费/结算/退款生命周期。
// 实现 relaycommon.BillingSettler 接口。
type BillingSession struct {
	relayInfo          *relaycommon.RelayInfo
	funding            FundingSource
	preConsumedQuota   int  // 实际预扣额度（信任用户可能为 0）
	tokenConsumed      int  // 令牌额度实际扣减量
	extraReserved      int  // 发送前补充预扣的额度（订阅退款时需要单独回滚）
	settledTargetQuota int  // funding 已提交结算的目标实收额度（供令牌调整重试对账）
	trusted            bool // 是否命中信任额度旁路
	fundingSettled     bool // funding.Settle 已成功，资金来源已提交
	settled            bool // Settle 全部完成（资金 + 令牌）
	refunded           bool // Refund 已调用
	zeroRefundPending  bool
	pendingRefund      *model.QuotaRefund
	usageReported      bool // One final report owns the charge, counters, log and compensation.
	mu                 sync.Mutex
}

// claimUsageReport prevents duplicate provider completions from incrementing
// counters or issuing compensation twice. Settle itself remains retryable.
func claimUsageReport(info *relaycommon.RelayInfo) bool {
	s, ok := info.Billing.(*BillingSession)
	if !ok {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refunded || s.usageReported || s.zeroRefundPending || s.pendingRefund != nil {
		return false
	}
	s.usageReported = true
	return true
}

func releaseUnsettledZeroUsageReport(info *relaycommon.RelayInfo, actualQuota int, settlementErr error) {
	if settlementErr == nil || actualQuota != 0 || info == nil {
		return
	}
	s, ok := info.Billing.(*BillingSession)
	if !ok {
		return
	}
	s.mu.Lock()
	if !s.settled && !s.refunded && (s.pendingRefund == nil || s.settledTargetQuota == 0) {
		s.zeroRefundPending = true
		if !s.fundingSettled && s.pendingRefund == nil {
			s.usageReported = false
		}
	}
	s.mu.Unlock()
}

// FinishZeroUsageRefund runs even when the HTTP response succeeded. A failed
// settlement does not necessarily produce a relay error. Never retry a wallet
// that has already settled just because its token still needs a refund.
func FinishZeroUsageRefund(c *gin.Context, info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	s, ok := info.Billing.(*BillingSession)
	if !ok {
		return
	}
	s.mu.Lock()
	if s.pendingRefund != nil && s.settledTargetQuota == 0 && !s.settled && !s.refunded {
		defer s.mu.Unlock()
		if err := s.settleRefundLocked(0); err != nil {
			common.SysError("zero-usage refund pending: " + err.Error())
		}
		return
	}
	if !s.zeroRefundPending || s.settled || s.refunded {
		s.mu.Unlock()
		return
	}
	if !s.fundingSettled {
		s.mu.Unlock()
		s.Refund(c)
		return
	}
	if s.settledTargetQuota != 0 || s.tokenConsumed <= 0 || info.IsPlayground {
		s.mu.Unlock()
		return
	}
	amount := s.tokenConsumed
	s.refunded = true
	common.BeginAsyncRefund()
	s.mu.Unlock()
	defer common.EndAsyncRefund()
	if err := model.RefundQuotaHold(0, 0, info.TokenId, info.TokenKey, amount); err != nil {
		common.SysError("failed to complete zero-usage token refund: " + err.Error())
	}
}

// A retry must finish only the unpaid difference. It must never turn an
// already billed request into a full cancellation refund.
func (s *BillingSession) settleRefundLocked(target int) error {
	if s.pendingRefund == nil {
		walletID, walletAmount, tokenAmount := 0, 0, 0
		if wf, ok := s.funding.(*WalletFunding); ok {
			walletID, walletAmount = wf.userId, max(0, wf.consumed-target)
		}
		if !s.relayInfo.IsPlayground {
			tokenAmount = max(0, s.tokenConsumed-target)
		}
		s.settledTargetQuota = target
		if sub, ok := s.funding.(*SubscriptionFunding); ok && !s.fundingSettled {
			if target == 0 && sub.requestId != "" && sub.preConsumed > 0 {
				s.pendingRefund = model.NewSubscriptionCancellation(sub.requestId, sub.subscriptionId, sub.preConsumed, max(s.extraReserved, sub.extraConsumed), s.relayInfo.TokenId, s.relayInfo.TokenKey, tokenAmount)
			} else {
				amount := max(0, int(sub.preConsumed)+sub.extraConsumed-target)
				s.pendingRefund = model.NewSubscriptionQuotaRefund(sub.subscriptionId, amount, s.relayInfo.TokenId, s.relayInfo.TokenKey, tokenAmount)
			}
		} else {
			s.pendingRefund = model.NewQuotaRefund(walletID, walletAmount, s.relayInfo.TokenId, s.relayInfo.TokenKey, tokenAmount)
		}
	}
	if err := s.pendingRefund.Apply(); err != nil {
		return err
	}
	if wf, ok := s.funding.(*WalletFunding); ok {
		wf.consumed = s.settledTargetQuota
	}
	if sub, ok := s.funding.(*SubscriptionFunding); ok && !s.fundingSettled {
		delta := s.settledTargetQuota - int(sub.preConsumed) - sub.extraConsumed
		sub.extraConsumed += delta
		s.relayInfo.SubscriptionPostDelta += int64(delta)
	}
	if !s.relayInfo.IsPlayground {
		s.tokenConsumed = s.settledTargetQuota
	}
	s.pendingRefund = nil
	s.zeroRefundPending = false
	s.fundingSettled = true
	s.settled = true
	return nil
}

// Settle 根据实际消耗额度进行结算。
// 资金来源和令牌额度分两步提交：若资金来源已提交但令牌调整失败，
// 会标记 fundingSettled（保持 settled=false）以便重试时仅补偿调整令牌而不重复操作资金来源。
func (s *BillingSession) Settle(actualQuota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || s.refunded {
		return nil
	}
	if s.pendingRefund != nil {
		return s.settleRefundLocked(s.settledTargetQuota)
	}
	if actualQuota < 0 {
		return errors.New("invalid negative settlement")
	}

	qs := operation_setting.GetQuotaSetting()
	enforceOverdraftCap := s.relayInfo != nil && s.relayInfo.IsStream && qs.EnableStreamQuotaCutoff
	maxOverdraft := qs.MaxOverdraftQuota
	if maxOverdraft < 0 {
		maxOverdraft = 0
	}

	// Retry path when funding already settled on a previous attempt and only token adjustment failed.
	if s.fundingSettled {
		if s.relayInfo.IsPlayground {
			s.settled = true
			return nil
		}
		remTokDelta := s.settledTargetQuota - s.tokenConsumed
		if remTokDelta == 0 {
			s.settled = true
			return nil
		}
		var tokenErr error
		if remTokDelta > 0 && enforceOverdraftCap {
			var chargedTok int
			chargedTok, tokenErr = model.DeductTokenQuotaCappedAtOverdraft(
				s.relayInfo.TokenId,
				s.relayInfo.TokenKey,
				remTokDelta,
				maxOverdraft,
				s.relayInfo.TokenUnlimited,
			)
			if tokenErr == nil {
				s.tokenConsumed += chargedTok
			}
		} else if remTokDelta > 0 {
			tokenErr = model.DecreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, remTokDelta)
			if tokenErr == nil {
				s.tokenConsumed = s.settledTargetQuota
			}
		} else {
			return s.settleRefundLocked(s.settledTargetQuota)
		}
		if tokenErr == nil {
			s.settled = true
		}
		return tokenErr
	}

	fundingDelta := actualQuota - s.preConsumedQuota
	switch f := s.funding.(type) {
	case *WalletFunding:
		fundingDelta = actualQuota - f.consumed
	case *SubscriptionFunding:
		fundingDelta = actualQuota - (int(f.preConsumed) + f.extraConsumed)
	}
	tokenDelta := actualQuota - s.tokenConsumed
	if fundingDelta == 0 && (s.relayInfo.IsPlayground || tokenDelta == 0) {
		s.settledTargetQuota = actualQuota
		s.fundingSettled = true
		s.settled = true
		return nil
	}

	if fundingDelta <= 0 && (s.relayInfo.IsPlayground || tokenDelta <= 0) {
		switch s.funding.(type) {
		case *WalletFunding, *SubscriptionFunding:
			return s.settleRefundLocked(actualQuota)
		}
	}

	// A subscription has a hard limit in every request mode. Pay only from
	// the selected plan, leaving wallet fallback to the next admission.
	// Only enforce the token's overdraft cap when stream quota cutoff is active;
	// non-streaming (and cutoff-disabled) completions deliver the full response
	// and must not let a self-capped token limit reduce the subscription charge.
	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		charged, err := s.chargeSubscriptionStreamLocked(sub, actualQuota, maxOverdraft, true, !enforceOverdraftCap)
		if err != nil {
			return err
		}
		if charged < actualQuota {
			s.relayInfo.OverdraftAudit = &relaycommon.OverdraftCapAudit{
				ActualQuota: actualQuota, ChargedQuota: charged,
				UncollectedQuota: actualQuota - charged, MaxOverdraft: maxOverdraft,
			}
		}
		if int(sub.preConsumed)+sub.extraConsumed > charged || (!s.relayInfo.IsPlayground && s.tokenConsumed > charged) {
			return s.settleRefundLocked(charged)
		}
		s.settledTargetQuota = charged
		s.fundingSettled = true
		s.settled = true
		return nil
	}

	// Unified streaming overdraft-capped settlement for wallet + token budgets.
	if wf, isWallet := s.funding.(*WalletFunding); isWallet && enforceOverdraftCap &&
		(fundingDelta > 0 || (!s.relayInfo.IsPlayground && tokenDelta > 0)) {
		effectiveTarget := actualQuota
		appliedTokDelta := 0
		tokenGone := false
		if !s.relayInfo.IsPlayground {
			reqTokDelta := actualQuota - s.tokenConsumed
			if reqTokDelta > 0 {
				chargedTok, tokErr := model.DeductTokenQuotaCappedAtOverdraft(
					s.relayInfo.TokenId,
					s.relayInfo.TokenKey,
					reqTokDelta,
					maxOverdraft,
					s.relayInfo.TokenUnlimited,
				)
				if errors.Is(tokErr, model.ErrSettlementTokenMissing) {
					tokenGone = true
				} else if tokErr != nil {
					return tokErr
				} else {
					s.tokenConsumed += chargedTok
					appliedTokDelta = chargedTok
					effectiveTarget = s.tokenConsumed
				}
			}
		}

		reqWalletDelta := effectiveTarget - wf.consumed
		if reqWalletDelta > 0 {
			chargedWallet, walErr := wf.SettleWithOverdraftCap(reqWalletDelta, maxOverdraft)
			if walErr != nil {
				if appliedTokDelta > 0 {
					if rbErr := model.IncreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, appliedTokDelta); rbErr == nil {
						s.tokenConsumed -= appliedTokDelta
					}
				}
				return walErr
			}
			wf.consumed += chargedWallet
		}

		finalCharged := min(wf.consumed, effectiveTarget)
		s.settledTargetQuota = finalCharged
		if finalCharged < actualQuota {
			s.relayInfo.OverdraftAudit = &relaycommon.OverdraftCapAudit{
				ActualQuota:      actualQuota,
				ChargedQuota:     finalCharged,
				UncollectedQuota: actualQuota - finalCharged,
				MaxOverdraft:     maxOverdraft,
			}
		}

		if wf.consumed > finalCharged || (!s.relayInfo.IsPlayground && s.tokenConsumed > finalCharged) {
			return s.settleRefundLocked(finalCharged)
		}
		s.fundingSettled = true
		var tokenErr error
		if !s.relayInfo.IsPlayground && !tokenGone {
			remTokDelta := finalCharged - s.tokenConsumed
			if remTokDelta > 0 {
				tokenErr = model.DecreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, remTokDelta)
			}
			if tokenErr != nil {
				common.SysLog(fmt.Sprintf("error reconciling token quota to settled charge (userId=%d, tokenId=%d, delta=%d): %s",
					s.relayInfo.UserId, s.relayInfo.TokenId, remTokDelta, tokenErr.Error()))
			} else {
				s.tokenConsumed = finalCharged
			}
		}
		if tokenErr == nil {
			s.settled = true
		}
		return tokenErr
	}

	// 1) 调整资金来源（仅在尚未提交时执行，防止重复调用）
	if fundingDelta != 0 {
		if err := s.funding.Settle(fundingDelta); err != nil {
			return err
		}
	}
	switch f := s.funding.(type) {
	case *WalletFunding:
		f.consumed = actualQuota
	case *SubscriptionFunding:
		f.extraConsumed += fundingDelta
	}
	if s.funding.Source() == BillingSourceSubscription {
		s.relayInfo.SubscriptionPostDelta += int64(fundingDelta)
	}
	s.settledTargetQuota = actualQuota
	s.fundingSettled = true

	// 2) 调整令牌额度（订阅流式请求使用限额令牌时同样保护令牌透支底线）
	var tokenErr error
	if !s.relayInfo.IsPlayground && tokenDelta != 0 {
		if tokenDelta > 0 && enforceOverdraftCap {
			var chargedTok int
			chargedTok, tokenErr = model.DeductTokenQuotaCappedAtOverdraft(
				s.relayInfo.TokenId,
				s.relayInfo.TokenKey,
				tokenDelta,
				maxOverdraft,
				s.relayInfo.TokenUnlimited,
			)
			if tokenErr == nil {
				s.tokenConsumed += chargedTok
			}
		} else if tokenDelta > 0 {
			tokenErr = model.DecreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, tokenDelta)
			if tokenErr == nil {
				s.tokenConsumed = actualQuota
			}
		} else {
			return s.settleRefundLocked(actualQuota)
		}
		if tokenErr != nil {
			common.SysLog(fmt.Sprintf("error adjusting token quota after funding settled (userId=%d, tokenId=%d, delta=%d): %s",
				s.relayInfo.UserId, s.relayInfo.TokenId, tokenDelta, tokenErr.Error()))
		}
	}
	if tokenErr == nil {
		s.settled = true
	}
	return tokenErr
}

// Refund 在返回前将整笔退款提交或记录到恢复文件。
func (s *BillingSession) Refund(c *gin.Context) {
	s.mu.Lock()
	if s.pendingRefund != nil {
		defer s.mu.Unlock()
		if err := s.settleRefundLocked(s.settledTargetQuota); err != nil {
			common.SysError("settlement refund pending: " + err.Error())
		}
		return
	}
	if s.settled || s.refunded || !s.needsRefundLocked() {
		s.mu.Unlock()
		return
	}
	s.refunded = true
	common.BeginAsyncRefund()
	s.mu.Unlock()

	logger.LogInfo(c, fmt.Sprintf("用户 %d 请求失败, 返还预扣费（token_quota=%s, funding=%s）",
		s.relayInfo.UserId,
		logger.FormatQuota(s.tokenConsumed),
		s.funding.Source(),
	))

	defer common.EndAsyncRefund()
	tokenID, tokenKey, tokenAmount := s.relayInfo.TokenId, s.relayInfo.TokenKey, s.tokenConsumed
	if s.relayInfo.IsPlayground {
		tokenAmount = 0
	}
	var err error
	switch funding := s.funding.(type) {
	case *WalletFunding:
		err = model.RefundQuotaHold(funding.userId, funding.consumed, tokenID, tokenKey, tokenAmount)
	case *SubscriptionFunding:
		extra := max(s.extraReserved, funding.extraConsumed)
		err = model.NewSubscriptionCancellation(funding.requestId, funding.subscriptionId, funding.preConsumed, extra, tokenID, tokenKey, tokenAmount).Apply()
	default:
		err = s.funding.Refund()
		if err == nil && tokenAmount > 0 {
			err = model.RefundQuotaHold(0, 0, tokenID, tokenKey, tokenAmount)
		}
	}
	if err != nil {
		common.SysError("failed to complete billing refund: " + err.Error())
	}
}

// NeedsRefund 返回是否存在需要退还的预扣状态。
func (s *BillingSession) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.needsRefundLocked()
}

func (s *BillingSession) needsRefundLocked() bool {
	if s.pendingRefund != nil {
		return true
	}
	if s.settled || s.refunded || s.fundingSettled || s.usageReported {
		// fundingSettled 时资金来源已提交结算，不能再退预扣费
		return false
	}
	if s.tokenConsumed > 0 {
		return true
	}
	if wf, ok := s.funding.(*WalletFunding); ok && wf.consumed > 0 {
		return true
	}
	// 订阅可能在 tokenConsumed=0 时仍预扣了额度
	if sub, ok := s.funding.(*SubscriptionFunding); ok && (sub.preConsumed > 0 || sub.extraConsumed > 0) {
		return true
	}
	return false
}

// GetPreConsumedQuota 返回实际预扣的额度。
func (s *BillingSession) GetPreConsumedQuota() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.preConsumedQuota
}

func (s *BillingSession) streamReservation() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relayInfo.IsPlayground {
		return s.preConsumedQuota
	}
	return min(s.preConsumedQuota, s.tokenConsumed)
}

// Only confirmed charges change the session. A rejected estimate leaves both
// sides untouched so the guard can retry with the exact (unrounded) target.
func (s *BillingSession) chargeSubscriptionStreamLocked(sub *SubscriptionFunding, target, overdraft int, final, uncappedToken bool) (int, error) {
	reserved := int(sub.preConsumed) + sub.extraConsumed
	debit := model.SubscriptionStreamDebit{
		SubscriptionID: sub.subscriptionId, Reserved: reserved,
		TokenID: s.relayInfo.TokenId, TokenKey: s.relayInfo.TokenKey, TokenReserved: s.tokenConsumed,
		Playground: s.relayInfo.IsPlayground, MaxOverdraft: overdraft,
		UncappedToken: final && uncappedToken,
	}
	charged, err := debit.Charge(target, final)
	if err != nil || (!final && charged != target) {
		return charged, err
	}
	delta := max(0, charged-reserved)
	sub.extraConsumed += delta
	if !s.relayInfo.IsPlayground {
		s.tokenConsumed = max(s.tokenConsumed, charged)
	}
	if final {
		s.relayInfo.SubscriptionPostDelta += int64(delta)
	} else {
		s.preConsumedQuota += delta
		s.extraReserved += delta
		s.syncRelayInfo()
	}
	return charged, nil
}

// GetCollectedQuota 返回资金来源当前实际已成功扣收的额度（用于结算失败或透支封顶后的实收对账）。
func (s *BillingSession) GetCollectedQuota() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch f := s.funding.(type) {
	case *WalletFunding:
		return f.consumed
	case *SubscriptionFunding:
		return int(f.preConsumed) + f.extraConsumed
	default:
		return s.preConsumedQuota
	}
}

func (s *BillingSession) Reserve(targetQuota int) error {
	return s.reserve(targetQuota, false)
}

// ReserveBeforeSubmit 在发起上游请求前补扣，钱包余额必须覆盖差额。
// 任务重试换到更贵的渠道时使用，避免上游已经接受请求后才发现余额不足。
func (s *BillingSession) ReserveBeforeSubmit(targetQuota int) error {
	return s.reserve(targetQuota, true)
}

// ReserveStreamQuota 在流式生成过程中按增量原子追加预扣额度（允许最多透支 maxOverdraft），
// 使同一账户或同一限额令牌下的所有并发流共享同一份可用余额与透支缓冲。
// 返回 false 表示可用余额 + 透支缓冲不足以覆盖 targetQuota，调用方应立即熔断流。
func (s *BillingSession) ReserveStreamQuota(targetQuota int, maxOverdraft int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.settled || s.fundingSettled || s.refunded || s.usageReported || s.zeroRefundPending || s.pendingRefund != nil {
		return false, nil
	}
	if maxOverdraft < 0 {
		maxOverdraft = 0
	}

	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		if targetQuota <= s.preConsumedQuota && (s.relayInfo.IsPlayground || targetQuota <= s.tokenConsumed) {
			return true, nil
		}
		charged, err := s.chargeSubscriptionStreamLocked(sub, targetQuota, maxOverdraft, false, false)
		if errors.Is(err, model.ErrTokenInvalid) {
			return false, nil
		}
		return err == nil && charged == targetQuota, err
	}
	walletFunding, ok := s.funding.(*WalletFunding)
	if !ok {
		return false, errors.New("unsupported stream funding source")
	}
	if targetQuota <= s.preConsumedQuota {
		return true, nil
	}
	delta := targetQuota - s.preConsumedQuota
	if delta <= 0 {
		return true, nil
	}

	if _, err := model.ReserveUserQuotaWithOverdraft(walletFunding.userId, delta, maxOverdraft); err != nil {
		if errors.Is(err, model.ErrInsufficientUserQuota) {
			return false, nil
		}
		return false, err
	}

	if !s.relayInfo.IsPlayground {
		if _, tokenErr := model.ReserveTokenRemainQuotaWithOverdraft(
			s.relayInfo.TokenId,
			s.relayInfo.TokenKey,
			delta,
			maxOverdraft,
			s.relayInfo.TokenUnlimited,
		); tokenErr != nil {
			if rollbackErr := model.IncreaseUserQuota(walletFunding.userId, delta, false); rollbackErr != nil {
				walletFunding.consumed += delta
				common.SysError(fmt.Sprintf("failed to rollback wallet reserve after token denial (userId=%d, tokenId=%d, delta=%d): %v",
					walletFunding.userId, s.relayInfo.TokenId, delta, rollbackErr))
				return false, rollbackErr
			}
			if errors.Is(tokenErr, model.ErrInsufficientTokenQuota) || errors.Is(tokenErr, model.ErrTokenInvalid) {
				return false, nil
			}
			return false, tokenErr
		}
		s.tokenConsumed += delta
	}

	walletFunding.consumed += delta
	s.preConsumedQuota += delta
	s.extraReserved += delta
	s.trusted = false
	s.syncRelayInfo()
	return true, nil
}

func (s *BillingSession) reserve(targetQuota int, requireAvailableQuota bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.settled || s.fundingSettled || s.refunded || s.usageReported || s.zeroRefundPending || s.pendingRefund != nil {
		return errors.New("billing session closed")
	}
	if s.trusted && !requireAvailableQuota || targetQuota <= s.preConsumedQuota {
		return nil
	}

	delta := targetQuota - s.preConsumedQuota
	if delta <= 0 {
		return nil
	}

	if err := s.reserveFunding(delta, requireAvailableQuota); err != nil {
		return err
	}
	if err := s.reserveToken(delta); err != nil {
		s.rollbackFundingReserve(delta)
		return err
	}

	s.preConsumedQuota += delta
	s.tokenConsumed += delta
	s.extraReserved += delta
	if requireAvailableQuota {
		s.trusted = false
	}
	s.syncRelayInfo()
	return nil
}

// ---------------------------------------------------------------------------
// PreConsume — 统一预扣费入口（含信任额度旁路）
// ---------------------------------------------------------------------------

// preConsume 执行预扣费：信任检查 -> 令牌预扣 -> 资金来源预扣。
// 任一步骤失败时原子回滚已完成的步骤。
func (s *BillingSession) preConsume(c *gin.Context, quota int) *types.NewAPIError {
	effectiveQuota := quota

	// ---- 信任额度旁路 ----
	if s.shouldTrust(c) {
		s.trusted = true
		effectiveQuota = 0
		logger.LogInfo(c, fmt.Sprintf("用户 %d 额度充足, 信任且不需要预扣费 (funding=%s)", s.relayInfo.UserId, s.funding.Source()))
	} else if effectiveQuota > 0 {
		logger.LogInfo(c, fmt.Sprintf("用户 %d 需要预扣费 %s (funding=%s)", s.relayInfo.UserId, logger.FormatQuota(effectiveQuota), s.funding.Source()))
	}

	// ---- 1) 预扣令牌额度 ----
	if effectiveQuota > 0 {
		if err := PreConsumeTokenQuota(s.relayInfo, effectiveQuota); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		s.tokenConsumed = effectiveQuota
	}

	// ---- 2) 预扣资金来源 ----
	if err := s.funding.PreConsume(effectiveQuota); err != nil {
		// 预扣费失败，回滚令牌额度
		if s.tokenConsumed > 0 && !s.relayInfo.IsPlayground {
			if rollbackErr := model.RefundQuotaHold(0, 0, s.relayInfo.TokenId, s.relayInfo.TokenKey, s.tokenConsumed); rollbackErr != nil {
				common.SysError(fmt.Sprintf("error rolling back token quota (userId=%d, tokenId=%d, amount=%d, fundingErr=%s): %s",
					s.relayInfo.UserId, s.relayInfo.TokenId, s.tokenConsumed, err.Error(), rollbackErr.Error()))
			} else {
				s.tokenConsumed = 0
			}
		}
		// TODO: model 层应定义哨兵错误（如 ErrNoActiveSubscription），用 errors.Is 替代字符串匹配
		errMsg := err.Error()
		if errors.Is(err, model.ErrInsufficientUserQuota) || strings.Contains(errMsg, "预扣费额度失败") {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if strings.Contains(errMsg, "no active subscription") || strings.Contains(errMsg, "subscription quota insufficient") {
			return types.NewErrorWithStatusCode(fmt.Errorf("订阅额度不足或未配置订阅: %s", errMsg), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}

	s.preConsumedQuota = effectiveQuota

	// ---- 同步 RelayInfo 兼容字段 ----
	s.syncRelayInfo()

	return nil
}

func (s *BillingSession) reserveFunding(delta int, requireAvailableQuota bool) error {
	switch funding := s.funding.(type) {
	case *WalletFunding:
		if requireAvailableQuota {
			available, err := model.PreConsumeUserQuota(funding.userId, delta)
			if err != nil {
				if errors.Is(err, model.ErrInsufficientUserQuota) {
					return types.NewErrorWithStatusCode(
						fmt.Errorf("wallet quota insufficient: need=%d available=%d", delta, available),
						types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
						types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog(),
					)
				}
				return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			funding.consumed += delta
			return nil
		}
		if err := model.DecreaseUserQuota(funding.userId, delta, false); err != nil {
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		funding.consumed += delta
		return nil
	case *SubscriptionFunding:
		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, int64(delta)); err != nil {
			return types.NewErrorWithStatusCode(
				fmt.Errorf("订阅额度不足或未配置订阅: %s", err.Error()),
				types.ErrorCodeInsufficientUserQuota,
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		funding.extraConsumed += delta
		return nil
	default:
		return types.NewError(fmt.Errorf("unsupported funding source: %s", s.funding.Source()), types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
}

func (s *BillingSession) rollbackFundingReserve(delta int) {
	switch funding := s.funding.(type) {
	case *WalletFunding:
		if err := model.IncreaseUserQuota(funding.userId, delta, false); err != nil {
			common.SysLog("error rolling back wallet funding reserve: " + err.Error())
		} else {
			funding.consumed -= delta
		}
	case *SubscriptionFunding:
		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, -int64(delta)); err != nil {
			common.SysError("error rolling back subscription funding reserve: " + err.Error())
		} else {
			funding.extraConsumed -= delta
		}
	}
}

func (s *BillingSession) reserveToken(delta int) error {
	if delta <= 0 || s.relayInfo.IsPlayground {
		return nil
	}
	if err := PreConsumeTokenQuota(s.relayInfo, delta); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	return nil
}

// shouldTrust 统一信任额度检查，适用于钱包和订阅。
func (s *BillingSession) shouldTrust(c *gin.Context) bool {
	// 异步任务（ForcePreConsume=true）必须预扣全额，不允许信任旁路
	if s.relayInfo.ForcePreConsume {
		return false
	}

	trustQuota := operation_setting.GetQuotaSetting().TrustQuota
	if trustQuota <= 0 {
		return false
	}

	// 检查令牌是否充足
	tokenTrusted := s.relayInfo.TokenUnlimited
	if !tokenTrusted {
		tokenQuota := c.GetInt("token_quota")
		tokenTrusted = tokenQuota > trustQuota
	}
	if !tokenTrusted {
		return false
	}

	switch s.funding.Source() {
	case BillingSourceWallet:
		if s.relayInfo.UserQuota <= trustQuota {
			return false
		}
		if !common.RedisEnabled {
			return true
		}
		// A restored cache must not confer a prepayment exemption.
		balance, err := model.GetUserQuota(s.relayInfo.UserId, true)
		if err != nil || balance <= trustQuota {
			return false
		}
		if s.relayInfo.IsPlayground {
			return true
		}
		token, err := model.GetTokenByIds(s.relayInfo.TokenId, s.relayInfo.UserId)
		return err == nil && token.Status == common.TokenStatusEnabled && (token.UnlimitedQuota || token.RemainQuota > trustQuota)
	case BillingSourceSubscription:
		// 订阅不能启用信任旁路。原因：
		// 1. PreConsumeUserSubscription 要求 amount>0 来创建预扣记录并锁定订阅
		// 2. SubscriptionFunding.PreConsume 忽略参数，始终用 s.amount 预扣
		// 3. 若信任旁路将 effectiveQuota 设为 0，会导致 preConsumedQuota 与实际订阅预扣不一致
		return false
	default:
		return false
	}
}

// syncRelayInfo 将 BillingSession 的状态同步到 RelayInfo 的兼容字段上。
func (s *BillingSession) syncRelayInfo() {
	info := s.relayInfo
	info.FinalPreConsumedQuota = s.preConsumedQuota
	info.BillingSource = s.funding.Source()

	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		info.SubscriptionId = sub.subscriptionId
		info.SubscriptionPreConsumed = sub.preConsumed + int64(s.extraReserved)
		info.SubscriptionPostDelta = 0
		info.SubscriptionAmountTotal = sub.AmountTotal
		info.SubscriptionAmountUsedAfterPreConsume = sub.AmountUsedAfter + int64(s.extraReserved)
		info.SubscriptionPlanId = sub.PlanId
		info.SubscriptionPlanTitle = sub.PlanTitle
	} else {
		info.SubscriptionId = 0
		info.SubscriptionPreConsumed = 0
	}
}

// ---------------------------------------------------------------------------
// NewBillingSession 工厂 — 根据计费偏好创建会话并处理回退
// ---------------------------------------------------------------------------

// NewBillingSession 根据用户计费偏好创建 BillingSession，处理 subscription_first / wallet_first 的回退。
func NewBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*BillingSession, *types.NewAPIError) {
	if relayInfo == nil {
		return nil, types.NewError(fmt.Errorf("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	pref := common.NormalizeBillingPreference(relayInfo.UserSetting.BillingPreference)

	// 钱包路径需要先检查用户额度
	tryWallet := func() (*BillingSession, *types.NewAPIError) {
		userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if userQuota <= 0 {
			return nil, types.NewErrorWithStatusCode(
				fmt.Errorf("用户额度不足, 剩余额度: %s", logger.FormatQuota(userQuota)),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if userQuota-preConsumedQuota < 0 {
			return nil, types.NewErrorWithStatusCode(
				fmt.Errorf("预扣费额度失败, 用户剩余额度: %s, 需要预扣费额度: %s", logger.FormatQuota(userQuota), logger.FormatQuota(preConsumedQuota)),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		relayInfo.UserQuota = userQuota

		session := &BillingSession{
			relayInfo: relayInfo,
			funding:   &WalletFunding{userId: relayInfo.UserId},
		}
		if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	trySubscription := func() (*BillingSession, *types.NewAPIError) {
		subConsume := int64(preConsumedQuota)
		if subConsume <= 0 {
			subConsume = 1
		}
		session := &BillingSession{
			relayInfo: relayInfo,
			funding: &SubscriptionFunding{
				requestId: relayInfo.RequestId,
				userId:    relayInfo.UserId,
				modelName: relayInfo.OriginModelName,
				amount:    subConsume,
			},
		}
		// 必须传 subConsume 而非 preConsumedQuota，保证 SubscriptionFunding.amount、
		// preConsume 参数和 FinalPreConsumedQuota 三者一致，避免订阅多扣费。
		if apiErr := session.preConsume(c, int(subConsume)); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	switch pref {
	case "subscription_only":
		return trySubscription()
	case "wallet_only":
		return tryWallet()
	case "wallet_first":
		session, err := tryWallet()
		if err != nil {
			if err.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				return trySubscription()
			}
			return nil, err
		}
		return session, nil
	case "subscription_first":
		fallthrough
	default:
		hasSub, subCheckErr := model.HasActiveUserSubscription(relayInfo.UserId)
		if subCheckErr != nil {
			return nil, types.NewError(subCheckErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if !hasSub {
			return tryWallet()
		}
		session, apiErr := trySubscription()
		if apiErr != nil {
			if apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				// 仅当用户的活跃订阅允许钱包回退时才回退到钱包，否则返回订阅额度不足错误
				allowOverflow, overflowErr := model.UserActiveSubscriptionsAllowWalletOverflow(relayInfo.UserId)
				if overflowErr != nil {
					return nil, types.NewError(overflowErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
				}
				if allowOverflow {
					return tryWallet()
				}
				return nil, apiErr
			}
			return nil, apiErr
		}
		return session, nil
	}
}
