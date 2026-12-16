package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFinalChargePlanPurchaseUsesSpendableQuota(t *testing.T) {
	for _, mode := range []string{"private", "shared"} {
		t.Run(mode, func(t *testing.T) {
			_, user, _ := setupQuotaCache(t)
			common.RedisEnabled = mode == "shared"
			oldUnit := common.QuotaPerUnit
			common.QuotaPerUnit = 500000
			t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
			plan := SubscriptionPlan{Title: "wallet", Enabled: true, PriceAmount: 0.01, TotalAmount: 10000}
			require.NoError(t, DB.Create(&plan).Error)
			_, err := PreConsumeUserQuota(user.Id, 8000)
			require.NoError(t, err)
			require.ErrorContains(t, PurchaseSubscriptionWithBalance(user.Id, plan.Id), "余额不足")
			var count int64
			require.NoError(t, DB.Model(&SubscriptionOrder{}).Where("user_id = ?", user.Id).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, RefundQuotaHold(user.Id, 2000, 0, "", 0))
			require.NoError(t, PurchaseSubscriptionWithBalance(user.Id, plan.Id))
			got, err := GetUserQuota(user.Id, false)
			require.NoError(t, err)
			assert.Zero(t, got)
			FlushBatchUpdate()
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Zero(t, user.Quota)
			assert.Zero(t, user.BatchReserved)
			require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestFinalChargePlanOrderUsesTransactionConnection(t *testing.T) {
	setupUserUpdateTestState(t)
	user := User{Username: "order-user", Group: "default"}
	require.NoError(t, DB.Create(&user).Error)
	plan := SubscriptionPlan{Title: "order", TotalAmount: 800}
	require.NoError(t, DB.Create(&plan).Error)
	InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() { InvalidateSubscriptionPlanCache(plan.Id) })
	_, err := GetSubscriptionPlanById(plan.Id)
	require.NoError(t, err)
	// Another node updated the plan before this order was placed.
	require.NoError(t, DB.Model(&plan).Updates(map[string]any{"upgrade_group": "vip", "total_amount": 1200}).Error)
	order := SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, TradeNo: "plan-single-connection",
		PaymentProvider: PaymentProviderEpay, Status: common.TopUpStatusPending}
	require.NoError(t, DB.Create(&order).Error)
	for range 2 {
		require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, "", PaymentProviderEpay, ""))
	}
	var subs []UserSubscription
	require.NoError(t, DB.Where("user_id = ?", user.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
	assert.EqualValues(t, 1200, subs[0].AmountTotal)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.Equal(t, "vip", user.Group)
}

func TestFinalChargeRefundConflictCannotSplitGroup(t *testing.T) {
	_, user, token := setupQuotaCache(t)
	common.RedisEnabled = false
	original := NewQuotaRefund(0, 0, token.Id, token.Key, 500)
	require.NoError(t, original.Apply())
	path := getBatchJournalPath() + ".pending.refund-" + original.generation
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	other := NewQuotaRefund(user.Id, 4000, token.Id, token.Key, 4000)
	other.generation = original.generation
	require.ErrorIs(t, other.Apply(), errBatchPayloadConflict)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	quota, err := GetUserQuota(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, 11000, quota)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Equal(t, 11000, user.Quota)
	assert.Equal(t, 11500, token.RemainQuota)
}

func TestFinalChargeRefundConflictAfterRestart(t *testing.T) {
	_, user, token := setupQuotaCache(t)
	common.RedisEnabled = false
	_, err := PreConsumeUserQuota(user.Id, 5000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 5000, false)
	require.NoError(t, err)
	FlushBatchUpdate()
	refund := NewQuotaRefund(user.Id, 4000, token.Id, token.Key, 4000)
	require.NoError(t, refund.Apply())
	path := getBatchJournalPath() + ".pending.refund-" + refund.generation
	items, exists, err := loadAndValidateJournalFile(path)
	require.NoError(t, err)
	require.True(t, exists)
	require.Len(t, items, 2)
	items[1].QuotaDelta = 500
	require.NoError(t, writeBatchJournal(getBatchJournalPath(), items[1:]))
	ResetBatchUpdaterForTest()
	require.Error(t, RecoverBatchUpdateJournal())
	FlushBatchUpdate()
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Equal(t, 6000, user.Quota)
	assert.Equal(t, 6000, token.RemainQuota)
	assert.FileExists(t, path)
	assert.FileExists(t, getBatchJournalPath())
}

func TestFinalChargeManualCreditUsesProviderUnits(t *testing.T) {
	setupUserUpdateTestState(t)
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	user := User{Username: "manual-credit", Quota: 5000}
	require.NoError(t, DB.Create(&user).Error)
	up := TopUp{TradeNo: "credit-creem", UserId: user.Id, PaymentProvider: PaymentProviderCreem,
		Amount: 1000, Money: 1, Status: common.TopUpStatusPending}
	require.NoError(t, DB.Create(&up).Error)
	for range 2 {
		require.NoError(t, ManualCompleteTopUp(up.TradeNo, ""))
	}
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.Equal(t, 6000, user.Quota)
	var logs int64
	require.NoError(t, DB.Model(&Log{}).Where("type = ?", LogTypeTopup).Count(&logs).Error)
	assert.EqualValues(t, 1, logs)
}

func TestFinalChargeCreditRequiresWallet(t *testing.T) {
	setupUserUpdateTestState(t)
	up := TopUp{TradeNo: "credit-missing", UserId: 909, PaymentProvider: PaymentProviderCreem,
		Amount: 500, Money: 1, Status: common.TopUpStatusPending}
	require.NoError(t, DB.Create(&up).Error)
	require.Error(t, RechargeCreem(up.TradeNo, "", "", ""))
	require.NoError(t, DB.First(&up, up.Id).Error)
	assert.Equal(t, common.TopUpStatusPending, up.Status)
}

func TestFinalChargeCreditLimitRollback(t *testing.T) {
	oldUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
	for _, tc := range []struct {
		name     string
		amount   int64
		provider string
		want     error
	}{
		{"wallet overflow", 1000, PaymentProviderCreem, ErrTopUpQuotaLimitExceeded},
		{"conversion overflow", 1 << 62, PaymentProviderEpay, ErrInvalidTopUpQuota},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupUserUpdateTestState(t)
			user := User{Username: "credit-limit", Quota: common.MaxQuota - 500}
			require.NoError(t, DB.Create(&user).Error)
			up := TopUp{TradeNo: "oversize", UserId: user.Id, PaymentProvider: tc.provider,
				Amount: tc.amount, Money: 1, Status: common.TopUpStatusPending}
			require.NoError(t, DB.Create(&up).Error)
			require.ErrorIs(t, ManualCompleteTopUp(up.TradeNo, ""), tc.want)
			require.NoError(t, DB.First(&up, up.Id).Error)
			assert.Equal(t, common.TopUpStatusPending, up.Status)
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, common.MaxQuota-500, user.Quota)
		})
	}
}

func TestFinalChargeRewardsWithLostCommitReply(t *testing.T) {
	for _, method := range []string{"checkin", "compensation", "refund"} {
		t.Run(method, func(t *testing.T) {
			_, user, token := setupQuotaCache(t)
			common.BatchUpdateEnabled = false
			_, err := PreConsumeUserQuota(user.Id, 1000)
			require.NoError(t, err)
			_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 1000, false)
			require.NoError(t, err)
			var credit func() error
			switch method {
			case "checkin":
				require.NoError(t, DB.AutoMigrate(&Checkin{}))
				require.NoError(t, DB.Where("user_id = ?", user.Id).Delete(&Checkin{}).Error)
				t.Cleanup(func() { DB.Where("user_id = ?", user.Id).Delete(&Checkin{}) })
				setting := operation_setting.GetCheckinSetting()
				old := *setting
				t.Cleanup(func() { *setting = old })
				*setting = operation_setting.CheckinSetting{Enabled: true, MinQuota: 1000, MaxQuota: 1000}
				yesterday, _ := yesterdayQuotaRange()
				require.NoError(t, DB.Create(&Log{UserId: user.Id, Type: LogTypeConsume, CreatedAt: yesterday + 60, Quota: 10000}).Error)
				credit = func() error { _, err := UserCheckin(user.Id); return err }
			case "compensation":
				setting := emptyResponseCompensationTestSetting()
				setting.MinQualificationAmount = 0
				entry := createEmptyResponseCompensationTestRecord(t, user.Id, "credit-test", 2000, setting)
				credit = func() error {
					_, err := ClaimEmptyResponseCompensations(user.Id, []int{entry.Id}, setting)
					return err
				}
			case "refund":
				require.NoError(t, ensureBatchIdempotencyReady(DB))
				refund := NewQuotaRefund(user.Id, 1000, token.Id, token.Key, 1000)
				credit = refund.Apply
			}
			original := DB
			sqlDB, err := DB.DB()
			require.NoError(t, err)
			defer func() { DB = original }()
			DB = original.Session(&gorm.Session{NewDB: true, Context: t.Context()})
			DB.Statement.ConnPool = &ledgerLostReplyPool{sqlDB}
			err = credit()
			DB = original
			require.Error(t, err)
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, 11000, user.Quota)
			got, err := GetUserQuota(user.Id, false)
			require.NoError(t, err)
			assert.Equal(t, 11000, got)
			if method == "checkin" {
				require.ErrorContains(t, credit(), "今日已签到")
			} else {
				require.NoError(t, credit())
			}
			FlushBatchUpdate()
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, 11000, user.Quota)
			if method == "refund" {
				key, err := GetTokenByKey(token.Key, false)
				require.NoError(t, err)
				assert.Equal(t, 11000, key.RemainQuota)
				assert.Zero(t, key.UsedQuota)
			}
		})
	}
}

func TestFinalChargeCreditWithLostCommitReply(t *testing.T) {
	for _, method := range []string{"affiliate", "redeem", "manual", PaymentProviderStripe, PaymentProviderCreem, PaymentProviderWaffo, PaymentProviderWaffoPancake, PaymentProviderEpay} {
		t.Run(method, func(t *testing.T) {
			_, user, _ := setupQuotaCache(t)
			common.BatchUpdateEnabled = false
			oldUnit := common.QuotaPerUnit
			common.QuotaPerUnit = 500000
			t.Cleanup(func() { common.QuotaPerUnit = oldUnit })
			require.NoError(t, DB.Model(&user).Update("aff_quota", 500000).Error)
			code := Redemption{Key: "credit-test", Status: common.RedemptionCodeStatusEnabled, Quota: 500000}
			require.NoError(t, DB.Create(&code).Error)
			up := TopUp{TradeNo: "credit-order", UserId: user.Id, PaymentProvider: method, Amount: 1, Money: 1, Status: common.TopUpStatusPending}
			if method == PaymentProviderCreem {
				up.Amount = 500000
			}
			require.NoError(t, DB.Create(&up).Error)
			_, err := PreConsumeUserQuota(user.Id, 1000)
			require.NoError(t, err)
			got, err := GetUserQuota(user.Id, false)
			require.NoError(t, err)
			require.Equal(t, 10000, got)
			original := DB
			sqlDB, err := DB.DB()
			require.NoError(t, err)
			defer func() { DB = original }()
			DB = original.Session(&gorm.Session{NewDB: true, Context: t.Context()})
			DB.Statement.ConnPool = &ledgerLostReplyPool{sqlDB}
			switch method {
			case "affiliate":
				err = user.TransferAffQuotaToQuota(500000)
			case "redeem":
				_, err = Redeem(code.Key, user.Id)
			case "manual":
				err = ManualCompleteTopUp(up.TradeNo, "")
			case PaymentProviderStripe:
				err = Recharge(up.TradeNo, "customer-test", "")
			case PaymentProviderCreem:
				err = RechargeCreem(up.TradeNo, "", "", "")
			case PaymentProviderWaffo:
				err = RechargeWaffo(up.TradeNo, "")
			case PaymentProviderWaffoPancake:
				err = RechargeWaffoPancake(up.TradeNo)
			case PaymentProviderEpay:
				_, err = RechargeEpay(up.TradeNo, "", "")
			}
			DB = original
			require.Error(t, err)
			require.NoError(t, DB.First(&user, user.Id).Error)
			require.Equal(t, 510000, user.Quota)
			got, err = GetUserQuota(user.Id, false)
			require.NoError(t, err)
			assert.Equal(t, user.Quota, got)
		})
	}
}
