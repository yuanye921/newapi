package service

import (
	"gorm.io/gorm"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFinalChargeSubscriptionModes(t *testing.T) {
	for _, tc := range []struct {
		name           string
		stream, cutoff bool
	}{
		{"ordinary", false, true}, {"cutoff disabled", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, s := subscriptionStreamFixture(t, 15000, 200000, false, false)
			info.IsStream = tc.stream
			operation_setting.GetQuotaSetting().EnableStreamQuotaCutoff = tc.cutoff
			require.NoError(t, SettleBilling(c, info, 100000))
			require.NoError(t, s.Settle(100000))
			var sub model.UserSubscription
			var key model.Token
			require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
			require.NoError(t, model.DB.First(&key, info.TokenId).Error)
			assert.EqualValues(t, 15000, sub.AmountUsed)
			assert.Equal(t, 15000, key.UsedQuota)
			assert.Equal(t, 185000, key.RemainQuota)
			assert.Equal(t, 15000, s.GetCollectedQuota())
			require.NotNil(t, info.OverdraftAudit)
			assert.Equal(t, 85000, info.OverdraftAudit.UncollectedQuota)
		})
	}
}

func TestFinalChargeInactivePlan(t *testing.T) {
	for _, mode := range []string{"cancelled", "expired"} {
		t.Run(mode, func(t *testing.T) {
			_, info, s := subscriptionStreamFixture(t, 100000, 100000, false, false)
			db := model.DB.Model(&model.UserSubscription{}).Where("id = ?", info.SubscriptionId)
			if mode == "cancelled" {
				require.NoError(t, db.Update("status", "cancelled").Error)
			} else {
				require.NoError(t, db.Update("end_time", time.Now().Unix()-60).Error)
			}
			allowed, err := s.ReserveStreamQuota(80000, 0)
			require.NoError(t, err)
			assert.False(t, allowed)
			assert.Equal(t, 2000, s.GetPreConsumedQuota())
			require.NoError(t, s.Settle(45000))
			var sub model.UserSubscription
			require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
			assert.EqualValues(t, 45000, sub.AmountUsed)
		})
	}
}

func TestFinalChargeAfterTokenChange(t *testing.T) {
	for _, funding := range []string{BillingSourceSubscription, BillingSourceWallet} {
		for _, mode := range []string{"disabled", "deleted", "gone", "exhausted", "deleted batch"} {
			t.Run(funding+"/"+mode, func(t *testing.T) {
				balance, want := 50000, 45000
				if mode == "exhausted" {
					balance, want = 10000, 15000
				}
				_, info, s := subscriptionStreamFixture(t, 100000, balance, false, mode == "deleted batch")
				operation_setting.GetQuotaSetting().MaxOverdraftQuota = 5000
				if funding == BillingSourceWallet {
					user := model.User{Id: info.UserId, Username: "final-user", AffCode: "final", Quota: 98000, Status: common.UserStatusEnabled}
					require.NoError(t, model.DB.Create(&user).Error)
					s.funding = &WalletFunding{userId: info.UserId, consumed: 2000}
					s.syncRelayInfo()
				}
				var tk model.Token
				require.NoError(t, model.DB.First(&tk, info.TokenId).Error)
				switch mode {
				case "disabled":
					require.NoError(t, model.DB.Model(&tk).Update("status", common.TokenStatusDisabled).Error)
				case "gone":
					require.NoError(t, model.DB.Unscoped().Delete(&tk).Error)
				case "deleted", "deleted batch":
					if mode == "deleted batch" {
						ok, err := s.ReserveStreamQuota(6000, 0)
						require.NoError(t, err)
						require.True(t, ok)
					}
					require.NoError(t, tk.Delete())
				case "exhausted":
					ok, err := s.ReserveStreamQuota(10000, 0)
					require.NoError(t, err)
					require.True(t, ok)
					_, err = model.ValidateUserToken(tk.Key)
					require.ErrorIs(t, err, model.ErrTokenInvalid)
				}
				ok, _ := s.ReserveStreamQuota(11000, 5000)
				assert.False(t, ok)
				require.NoError(t, s.Settle(45000))
				require.NoError(t, s.Settle(45000))
				model.FlushBatchUpdate()
				assert.Equal(t, want, s.GetCollectedQuota())
				if funding == BillingSourceWallet {
					var user model.User
					require.NoError(t, model.DB.First(&user, info.UserId).Error)
					assert.Equal(t, 100000-want, user.Quota)
				} else {
					var sub model.UserSubscription
					require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
					assert.EqualValues(t, want, sub.AmountUsed)
				}
				if mode == "gone" {
					assert.ErrorIs(t, model.DB.Unscoped().First(&tk, info.TokenId).Error, gorm.ErrRecordNotFound)
					return
				}
				require.NoError(t, model.DB.Unscoped().First(&tk, info.TokenId).Error)
				assert.Equal(t, want, tk.UsedQuota)
				assert.Equal(t, balance-want, tk.RemainQuota)
				switch mode {
				case "disabled":
					assert.Equal(t, common.TokenStatusDisabled, tk.Status)
				case "exhausted":
					assert.Equal(t, common.TokenStatusExhausted, tk.Status)
				default:
					assert.True(t, tk.DeletedAt.Valid)
				}
			})
		}
	}
}

func TestFinalChargeNextRequestWalletFallback(t *testing.T) {
	c, info, s := subscriptionStreamFixture(t, 15000, 200000, false, false)
	info.IsStream = false
	info.UserSetting.BillingPreference = "subscription_first"
	info.UserSetting.QuotaWarningThreshold = -1
	user := model.User{Id: info.UserId, Username: "next-charge", AffCode: "next-charge", Quota: 500000, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	// The shared SQLite fixture may already contain the plan schema.
	// Keep this case independent of the order of migration tests.
	for _, table := range []any{&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}} {
		if !model.DB.Migrator().HasTable(table) {
			require.NoError(t, model.DB.Migrator().CreateTable(table))
			t.Cleanup(func() { require.NoError(t, model.DB.Migrator().DropTable(table)) })
		}
	}
	plan := model.SubscriptionPlan{Title: "capped-plan"}
	require.NoError(t, model.DB.Create(&plan).Error)
	t.Cleanup(func() { model.DB.Delete(&plan) })
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", info.SubscriptionId).Updates(map[string]any{
		"plan_id": plan.Id, "end_time": time.Now().Unix() + 3600, "allow_wallet_overflow": false,
	}).Error)
	require.NoError(t, s.Settle(100000))
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	assert.Equal(t, 500000, user.Quota)
	info.Billing = nil
	info.RequestId = common.GetUUID()
	require.NotNil(t, PreConsumeBilling(c, 2000, info))
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", info.SubscriptionId).Update("allow_wallet_overflow", true).Error)
	info.RequestId = common.GetUUID()
	require.Nil(t, PreConsumeBilling(c, 2000, info))
	require.Equal(t, BillingSourceWallet, info.BillingSource)
	require.NoError(t, info.Billing.Settle(100000))
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	var token model.Token
	require.NoError(t, model.DB.First(&token, info.TokenId).Error)
	assert.Equal(t, 400000, user.Quota)
	assert.Equal(t, 115000, token.UsedQuota)
}

func TestFinalChargeWalletSmallToken(t *testing.T) {
	for _, tc := range []struct {
		name           string
		stream, cutoff bool
		want           int
	}{
		{"non-stream", false, true, 100000},
		{"cutoff disabled", true, false, 100000},
		{"cutoff enabled", true, true, 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, s := subscriptionStreamFixture(t, 100000, 2000, false, false)
			info.IsStream = tc.stream
			info.UserSetting.QuotaWarningThreshold = -1
			operation_setting.GetQuotaSetting().EnableStreamQuotaCutoff = tc.cutoff
			u := model.User{Id: info.UserId, Username: "small-token", AffCode: "quota", Quota: 498000, Status: common.UserStatusEnabled}
			require.NoError(t, model.DB.Create(&u).Error)
			s.funding = &WalletFunding{userId: info.UserId, consumed: 2000}
			s.syncRelayInfo()
			if tc.stream && tc.cutoff {
				guard := NewStreamQuotaGuard(info)
				require.NotNil(t, guard)
				allowed, bill, _ := guard.InspectFrame(`{"type":"response.completed","response":{"usage":{"output_tokens":100000},"output":[{"type":"message","content":[{"type":"output_text","text":"unreserved answer"}]}]}}`)
				assert.False(t, allowed)
				assert.NotContains(t, bill, "unreserved answer")
				assert.Contains(t, bill, "100000")
			}
			require.NoError(t, SettleBilling(c, info, 100000))
			require.NoError(t, s.Settle(100000))
			require.NoError(t, model.DB.First(&u, u.Id).Error)
			var token model.Token
			require.NoError(t, model.DB.First(&token, info.TokenId).Error)
			assert.Equal(t, 500000-tc.want, u.Quota)
			assert.Equal(t, tc.want, token.UsedQuota)
			assert.Equal(t, 2000-tc.want, token.RemainQuota)
			assert.Equal(t, tc.want, s.GetCollectedQuota())
			if tc.want < 100000 {
				require.NotNil(t, info.OverdraftAudit)
				assert.Equal(t, 100000-tc.want, info.OverdraftAudit.UncollectedQuota)
			}
		})
	}
}

func TestFinalChargeNonStreamSubscriptionIgnoresSelfCappedToken(t *testing.T) {
	for _, tc := range []struct {
		name           string
		stream, cutoff bool
	}{
		{"non-stream with cutoff enabled", false, true},
		{"stream with cutoff disabled", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, s := subscriptionStreamFixture(t, 100000, 2000, false, false)
			info.IsStream = tc.stream
			operation_setting.GetQuotaSetting().EnableStreamQuotaCutoff = tc.cutoff
			operation_setting.GetQuotaSetting().MaxOverdraftQuota = 0

			require.NoError(t, SettleBilling(c, info, 100000))
			var sub model.UserSubscription
			var key model.Token
			require.NoError(t, model.DB.First(&sub, info.SubscriptionId).Error)
			require.NoError(t, model.DB.First(&key, info.TokenId).Error)
			assert.EqualValues(t, 100000, sub.AmountUsed)
			assert.Equal(t, 100000, key.UsedQuota)
			assert.Equal(t, -98000, key.RemainQuota)
			assert.Equal(t, 100000, s.GetCollectedQuota())
			assert.Nil(t, info.OverdraftAudit)
		})
	}
}

func TestFinalChargeAfterUserChangeWithoutRedis(t *testing.T) {
	for _, batch := range []bool{false, true} {
		for _, mode := range []string{"disabled", "deleted"} {
			t.Run(mode, func(t *testing.T) {
				c, info, s := subscriptionStreamFixture(t, 100000, 50000, false, batch)
				info.IsStream = true
				operation_setting.GetQuotaSetting().EnableStreamQuotaCutoff = true
				operation_setting.GetQuotaSetting().MaxOverdraftQuota = 5000

				u := model.User{
					Id:       info.UserId,
					Username: "user-change-settle",
					AffCode:  "ucs1",
					Quota:    98000,
					Status:   common.UserStatusEnabled,
				}
				require.NoError(t, model.DB.Create(&u).Error)
				s.funding = &WalletFunding{userId: info.UserId, consumed: 2000}
				s.syncRelayInfo()

				if mode == "disabled" {
					require.NoError(t, model.DB.Model(&u).Update("status", common.UserStatusDisabled).Error)
				} else {
					require.NoError(t, u.Delete())
				}

				require.NoError(t, SettleBilling(c, info, 45000))
				require.NoError(t, s.Settle(45000))
				model.FlushBatchUpdate()

				require.NoError(t, model.DB.Unscoped().First(&u, info.UserId).Error)
				var tk model.Token
				require.NoError(t, model.DB.First(&tk, info.TokenId).Error)
				assert.Equal(t, 45000, s.GetCollectedQuota())
				assert.Equal(t, 55000, u.Quota)
				assert.Equal(t, 45000, tk.UsedQuota)
				assert.Equal(t, 5000, tk.RemainQuota)
			})
		}
	}
}
