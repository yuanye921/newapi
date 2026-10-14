package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEpayNotifyAtomicSettlement(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	oldAddress, oldID, oldKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	oldMethods, oldUnit := operation_setting.PayMethods, common.QuotaPerUnit
	oldDB, oldLogDB, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	t.Cleanup(func() {
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = oldAddress, oldID, oldKey
		operation_setting.PayMethods, common.QuotaPerUnit = oldMethods, oldUnit
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLogDB, oldRedis
	})
	operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = "https://pay.invalid", "test-merchant", "test-secret"
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}}
	common.QuotaPerUnit = 500000
	for _, tc := range []struct {
		name, provider, status          string
		amount                          int64
		quota                           int
		missingUser, failWrite, success bool
	}{
		{name: "success and duplicate", amount: 2, quota: 3, success: true},
		{name: "missing user", amount: 2, missingUser: true},
		{name: "wallet write failure", amount: 2, failWrite: true},
		{name: "does not settle alipay f2f order", amount: 2, provider: model.PaymentProviderAlipayF2F},
		{name: "expired order", amount: 2, status: common.TopUpStatusExpired},
		{name: "oversized amount", amount: 9223372036854775807},
		{name: "wallet ceiling", amount: 2, quota: common.MaxQuota - 1000000},
		{name: "highest valid balance", amount: 2, quota: common.MaxQuota - 1 - 1000000, success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupModelListControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.Log{}))
			if !tc.missingUser {
				require.NoError(t, db.Create(&model.User{Id: 1, Username: "payer", Quota: tc.quota}).Error)
			}
			provider, status := tc.provider, tc.status
			if provider == "" {
				provider = model.PaymentProviderEpay
			}
			if status == "" {
				status = common.TopUpStatusPending
			}
			order := &model.TopUp{UserId: 1, TradeNo: "epay-test", Amount: tc.amount, Money: 14, PaymentMethod: "wxpay", PaymentProvider: provider, Status: status}
			require.NoError(t, db.Create(order).Error)
			if tc.failWrite {
				require.NoError(t, db.Exec(`CREATE TRIGGER reject_quota_update BEFORE UPDATE OF quota ON users BEGIN SELECT RAISE(ABORT, 'test write failure'); END`).Error)
			}
			params := epay.GenerateParams(map[string]string{"out_trade_no": order.TradeNo, "type": "alipay", "trade_status": epay.StatusTradeSuccess, "money": "14.00"}, operation_setting.EpayKey)
			query := url.Values{}
			for key, value := range params {
				query.Set(key, value)
			}
			for i := 0; i < 2; i++ {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/api/user/epay/notify?"+query.Encode(), nil)
				EpayNotify(ctx)
				want := "fail"
				if tc.success {
					want = "success"
				}
				assert.Equal(t, want, recorder.Body.String())
			}
			var saved model.TopUp
			require.NoError(t, db.First(&saved, order.Id).Error)
			var logs int64
			require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeTopup).Count(&logs).Error)
			wantQuota := tc.quota
			if tc.success {
				assert.Equal(t, common.TopUpStatusSuccess, saved.Status)
				assert.Equal(t, "alipay", saved.PaymentMethod)
				assert.Positive(t, saved.CompleteTime)
				assert.EqualValues(t, 1, logs)
				wantQuota += 1000000
			} else {
				assert.Equal(t, status, saved.Status)
				assert.Equal(t, "wxpay", saved.PaymentMethod)
				assert.Zero(t, saved.CompleteTime)
				assert.Zero(t, logs)
			}
			if !tc.missingUser {
				var user model.User
				require.NoError(t, db.First(&user, 1).Error)
				assert.Equal(t, wantQuota, user.Quota)
			}
		})
	}
}

func TestRequestEpayRejectsUnsettleableOrders(t *testing.T) {
	oldDisplay, oldMinimum := operation_setting.GetGeneralSetting().QuotaDisplayType, operation_setting.MinTopUp
	oldUnit := common.QuotaPerUnit
	oldDB, oldLogDB, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	t.Cleanup(func() {
		operation_setting.GetGeneralSetting().QuotaDisplayType, operation_setting.MinTopUp = oldDisplay, oldMinimum
		common.QuotaPerUnit = oldUnit
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLogDB, oldRedis
	})
	operation_setting.MinTopUp, common.QuotaPerUnit = 1, 500000
	for _, tc := range []struct {
		name, display, body, message string
		quota                        int
	}{
		{"amount overflow", operation_setting.QuotaDisplayTypeUSD, `{"amount":4295,"payment_method":"alipay"}`, "充值额度超出上限，请减少充值数量", 0},
		{"wallet overflow", operation_setting.QuotaDisplayTypeUSD, `{"amount":2,"payment_method":"alipay"}`, "充值后余额超出上限，请减少充值数量", common.MaxQuota - 1000000},
		{"token display overflow", operation_setting.QuotaDisplayTypeTokens, `{"amount":2147500000,"payment_method":"alipay"}`, "充值额度超出上限，请减少充值数量", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.GetGeneralSetting().QuotaDisplayType = tc.display
			db := setupModelListControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.TopUp{}))
			require.NoError(t, db.Create(&model.User{Id: 1, Username: "checkout", Quota: tc.quota}).Error)
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Set("id", 1)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/pay", strings.NewReader(tc.body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			RequestEpay(ctx)
			assert.JSONEq(t, `{"message":"error","data":"`+tc.message+`"}`, recorder.Body.String())
			var count int64
			require.NoError(t, db.Model(&model.TopUp{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}
