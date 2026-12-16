package service

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	BillingSourceWallet       = "wallet"
	BillingSourceSubscription = "subscription"
)

// PreConsumeBilling 根据用户计费偏好创建 BillingSession 并执行预扣费。
// 会话存储在 relayInfo.Billing 上，供后续 Settle / Refund 使用。
func PreConsumeBilling(c *gin.Context, preConsumedQuota int, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	if relayInfo != nil && relayInfo.QuotaClamp != nil {
		return types.NewErrorWithStatusCode(
			relayInfo.QuotaClamp,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if preConsumedQuota < 0 {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("pre-consume quota cannot be negative: %d", preConsumedQuota),
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if relayInfo != nil && relayInfo.Billing != nil {
		reserver, ok := relayInfo.Billing.(interface{ ReserveBeforeSubmit(int) error })
		if !ok {
			return types.NewErrorWithStatusCode(fmt.Errorf("billing session cannot reserve before submit"), types.ErrorCodeUpdateDataError, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
		}
		if err := reserver.ReserveBeforeSubmit(preConsumedQuota); err != nil {
			var apiErr *types.NewAPIError
			if errors.As(err, &apiErr) {
				return apiErr
			}
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		return nil
	}
	session, apiErr := NewBillingSession(c, relayInfo, preConsumedQuota)
	if apiErr != nil {
		return apiErr
	}
	relayInfo.Billing = session
	return nil
}

// ---------------------------------------------------------------------------
// SettleBilling — 后结算辅助函数
// ---------------------------------------------------------------------------

// SettleBilling 执行计费结算。如果 RelayInfo 上有 BillingSession 则通过 session 结算，
// 否则回退到旧的 PostConsumeQuota 路径（兼容按次计费等场景）。
func SettleBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) error {
	if relayInfo.Billing != nil {
		preConsumed := relayInfo.Billing.GetPreConsumedQuota()
		delta := actualQuota - preConsumed

		if delta > 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后补扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else if delta < 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后返还扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(-delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费与实际消耗一致，无需调整：%s（按次计费）",
				logger.FormatQuota(actualQuota),
			))
		}

		if err := relayInfo.Billing.Settle(actualQuota); err != nil {
			// Resolve a transient refund failure before computing the customer
			// charge and writing the audit. Retry the original receipt only.
			session, ok := relayInfo.Billing.(*BillingSession)
			if !ok {
				return err
			}
			session.mu.Lock()
			if session.pendingRefund != nil {
				err = session.settleRefundLocked(session.settledTargetQuota)
			}
			session.mu.Unlock()
			if err != nil {
				return err
			}
		}

		// 发送额度通知（订阅计费使用订阅剩余额度）
		if actualQuota != 0 {
			if relayInfo.BillingSource == BillingSourceSubscription {
				checkAndSendSubscriptionQuotaNotify(relayInfo)
			} else {
				checkAndSendQuotaNotify(relayInfo, actualQuota-preConsumed, preConsumed)
			}
		}
		return nil
	}

	// 回退：无 BillingSession 时使用旧路径
	quotaDelta := actualQuota - relayInfo.FinalPreConsumedQuota
	if quotaDelta != 0 {
		return PostConsumeQuota(relayInfo, quotaDelta, relayInfo.FinalPreConsumedQuota, true)
	}
	return nil
}

// effectiveAuditCollectedQuota returns the exact quota currently held from the customer
// for admin settlement_error auditing, even when actual usage is 0 and a pre-consume refund failed.
func effectiveAuditCollectedQuota(relayInfo *relaycommon.RelayInfo, rawQuota int, settlementErr error) int {
	if relayInfo == nil {
		return 0
	}
	if collector, ok := relayInfo.Billing.(interface{ GetCollectedQuota() int }); ok {
		return collector.GetCollectedQuota()
	}
	if relayInfo.OverdraftAudit != nil {
		return relayInfo.OverdraftAudit.ChargedQuota
	}
	if settlementErr != nil {
		return relayInfo.FinalPreConsumedQuota
	}
	return rawQuota
}

// effectiveChargedUserQuota returns the quota actually collected from the customer
// after accounting for streaming overdraft caps or settlement DB write failures.
func effectiveChargedUserQuota(relayInfo *relaycommon.RelayInfo, rawQuota int, settlementErr error) int {
	if relayInfo == nil || rawQuota <= 0 {
		return 0
	}
	if relayInfo.OverdraftAudit != nil {
		return relayInfo.OverdraftAudit.ChargedQuota
	}
	if settlementErr != nil {
		if collector, ok := relayInfo.Billing.(interface{ GetCollectedQuota() int }); ok {
			// A pending refund is a liability, not a second consumption. The
			// admin audit separately captures the full amount still held.
			return min(rawQuota, collector.GetCollectedQuota())
		}
		return relayInfo.FinalPreConsumedQuota
	}
	return rawQuota
}
