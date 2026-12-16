package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound20MidjourneyPrepayAndReturn(t *testing.T) {
	oldUnit, oldBatch := common.QuotaPerUnit, common.BatchUpdateEnabled
	common.QuotaPerUnit, common.BatchUpdateEnabled = 500000, false
	t.Cleanup(func() { common.QuotaPerUnit, common.BatchUpdateEnabled = oldUnit, oldBatch })
	t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "journal"))
	model.ResetBatchUpdaterForTest()
	t.Cleanup(model.ResetBatchUpdaterForTest)
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	for _, tc := range []struct {
		name        string
		mode, price int
		body        map[string]string
	}{
		{"imagine", relayconstant.RelayModeMidjourneyImagine, 50000, map[string]string{"prompt": "a meadow"}},
		{"swap", relayconstant.RelayModeSwapFace, 25000, map[string]string{"sourceBase64": "A", "targetBase64": "B"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Log{}, &model.Midjourney{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
			u := model.User{Username: "art", Quota: tc.price + 1000, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&u).Error)
			token := model.Token{UserId: u.Id, Key: "art-token", RemainQuota: 1000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, db.Create(&model.Channel{Id: 4, Name: "test"}).Error)
			var calls atomic.Int32
			var code atomic.Int32
			code.Store(23)
			var outstanding atomic.Bool
			started, release := make(chan struct{}), make(chan struct{})
			userID, walletTokenID := u.Id, token.Id
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				var user model.User
				var key model.Token
				if db.First(&user, userID).Error == nil && db.First(&key, walletTokenID).Error == nil {
					outstanding.Store(user.Quota == 1000 && key.RemainQuota == 1000)
				}
				if call == 2 && code.Load() == 22 {
					close(started)
					<-release
				}
				fmt.Fprintf(w, `{"code":%d,"result":"test-job","description":"test"}`, code.Load())
			}))
			defer upstream.Close()
			preference := "wallet_only"
			submit := func() *dto.MidjourneyResponse {
				c, _ := newAuthenticatedContext(t, http.MethodPost, "/mj/submit/"+tc.name, tc.body, u.Id)
				c.Set("channel_id", 4)
				c.Set("base_url", upstream.URL)
				info := &relaycommon.RelayInfo{
					UserId: userID, TokenId: token.Id, TokenKey: token.Key,
					RequestId: common.GetUUID(), StartTime: time.Now(), RelayMode: tc.mode,
					UsingGroup: "default", UserGroup: "default",
					UserSetting: dto.UserSetting{BillingPreference: preference, QuotaWarningThreshold: 1},
				}
				if tc.mode == relayconstant.RelayModeSwapFace {
					return relay.RelaySwapFace(c, info)
				}
				return relay.RelayMidjourneySubmit(c, info)
			}
			rejection := submit()
			require.NotNil(t, rejection)
			assert.Equal(t, "quota_not_enough", rejection.Description)
			assert.Zero(t, calls.Load())
			require.NoError(t, db.Model(&token).Update("remain_quota", u.Quota).Error)
			require.Nil(t, submit())
			assert.True(t, outstanding.Load())
			require.NoError(t, db.First(&u, u.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, tc.price+1000, u.Quota)
			assert.Equal(t, u.Quota, token.RemainQuota)
			var rejected model.Midjourney
			require.NoError(t, db.First(&rejected).Error)
			assert.Zero(t, rejected.Quota)
			assert.Equal(t, "100%", rejected.Progress)
			code.Store(22)
			first := make(chan *dto.MidjourneyResponse, 1)
			go func() { first <- submit() }()
			select {
			case <-started:
				rejection = submit()
				close(release)
				require.Nil(t, <-first)
				require.NotNil(t, rejection)
				assert.Equal(t, "quota_not_enough", rejection.Description)
			case result := <-first:
				t.Fatalf("first request finished before upstream accepted it: %v", result)
			}
			var accepted model.Midjourney
			require.NoError(t, db.Last(&accepted).Error)
			require.Equal(t, tc.price, accepted.Quota)
			assert.Equal(t, token.Id, accepted.TokenId)
			assert.EqualValues(t, 2, calls.Load())
			require.NoError(t, db.First(&u, u.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, 1000, u.Quota)
			assert.Equal(t, 1000, token.RemainQuota)
			require.NoError(t, db.Delete(&token).Error)
			oldStatus := accepted.Status
			accepted.Status = "FAILURE"
			savePolledMidjourneyTask(t.Context(), &accepted, oldStatus)
			savePolledMidjourneyTask(t.Context(), &accepted, oldStatus)
			require.NoError(t, db.First(&u, u.Id).Error)
			require.NoError(t, db.Unscoped().First(&token, token.Id).Error)
			assert.Equal(t, tc.price+1000, u.Quota)
			assert.Equal(t, u.Quota, token.RemainQuota)
			assert.Zero(t, token.UsedQuota)

			preference = "subscription_only"
			require.NoError(t, db.Model(&u).Update("quota", 0).Error)
			token = model.Token{UserId: userID, Key: "sub-token", RemainQuota: tc.price + 1000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
			require.NoError(t, db.Create(&token).Error)
			plan := model.SubscriptionPlan{Title: "art", Enabled: true, TotalAmount: 100000}
			require.NoError(t, db.Create(&plan).Error)
			sub := model.UserSubscription{UserId: userID, PlanId: plan.Id, AmountTotal: 100000, Status: "active", EndTime: time.Now().Add(time.Hour).Unix()}
			require.NoError(t, db.Create(&sub).Error)
			code.Store(1)
			require.Nil(t, submit())
			var subscribed model.Midjourney
			require.NoError(t, db.Last(&subscribed).Error)
			assert.Equal(t, sub.Id, subscribed.SubscriptionId)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, tc.price, sub.AmountUsed)
			oldStatus = subscribed.Status
			subscribed.Status = "FAILURE"
			savePolledMidjourneyTask(t.Context(), &subscribed, oldStatus)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			require.NoError(t, db.First(&u, userID).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Zero(t, sub.AmountUsed)
			assert.Zero(t, u.Quota)
			assert.Equal(t, tc.price+1000, token.RemainQuota)
		})
	}
}
