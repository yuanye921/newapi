package model

import (
	"context"
	"database/sql"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Post a separate debit at the boundary between an initial read and the
// settlement transaction. No scheduler timing or second connection is needed.
type beforeSettlementPool struct {
	*sql.DB
	debit func() error
}

func (p *beforeSettlementPool) GetDBConn() (*sql.DB, error) { return p.DB, nil }
func (p *beforeSettlementPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	if p.debit != nil {
		debit := p.debit
		p.debit = nil
		if err := debit(); err != nil {
			return nil, err
		}
	}
	return p.DB.BeginTx(ctx, opts)
}

func TestFinalChargeLocalBatchWithInterveningDebit(t *testing.T) {
	_, user, token := setupQuotaCache(t)
	common.RedisEnabled = false
	_, err := PreConsumeUserQuota(user.Id, 1000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 1000, false)
	require.NoError(t, err)
	require.NoError(t, RefundQuotaHold(user.Id, 500, token.Id, token.Key, 500))
	sqlDB, err := DB.DB()
	require.NoError(t, err)
	original := DB
	defer func() { DB = original }()
	pool := &beforeSettlementPool{DB: sqlDB}
	DB = original.Session(&gorm.Session{NewDB: true, Context: t.Context()})
	DB.Statement.ConnPool = pool
	pool.debit = func() error {
		return original.Model(&user).UpdateColumn("quota", gorm.Expr("quota - ?", 8000)).Error
	}
	charged, err := DeductUserQuotaCappedAtOverdraft(user.Id, 15000, 500)
	require.NoError(t, err)
	assert.Equal(t, 3000, charged)
	pool.debit = func() error {
		return original.Model(&token).UpdateColumns(map[string]any{
			"remain_quota": gorm.Expr("remain_quota - ?", 8000),
			"used_quota":   gorm.Expr("used_quota + ?", 8000),
		}).Error
	}
	charged, err = DeductTokenQuotaCappedAtOverdraft(token.Id, token.Key, 15000, 500, false)
	require.NoError(t, err)
	assert.Equal(t, 3000, charged)
	DB = original
	FlushBatchUpdate()
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Equal(t, -500, user.Quota)
	assert.Equal(t, -500, token.RemainQuota)
	assert.Equal(t, 11500, token.UsedQuota)
}

func TestFinalChargeLocalRefundRetriedBeforeFlush(t *testing.T) {
	_, user, token := setupQuotaCache(t)
	common.RedisEnabled = false
	_, err := PreConsumeUserQuota(user.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 8000, false)
	require.NoError(t, err)
	refund := NewQuotaRefund(user.Id, 4000, token.Id, token.Key, 4000)
	require.NoError(t, refund.Apply())
	require.NoError(t, refund.Apply())
	available, err := GetUserQuota(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, 7000, available)
	key, err := GetTokenByIds(token.Id, user.Id)
	require.NoError(t, err)
	assert.Equal(t, 7000, key.RemainQuota)
	assert.Equal(t, 4000, key.UsedQuota)
	charged, err := DeductUserQuotaCappedAtOverdraft(user.Id, 12000, 0)
	require.NoError(t, err)
	assert.Equal(t, 7000, charged)
	charged, err = DeductTokenQuotaCappedAtOverdraft(token.Id, token.Key, 12000, 0, false)
	require.NoError(t, err)
	assert.Equal(t, 7000, charged)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Zero(t, user.Quota)
	assert.Zero(t, token.RemainQuota)
	assert.Equal(t, 11000, token.UsedQuota)
	assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
}

func TestFinalChargeExhaustedTokenConcurrentChanges(t *testing.T) {
	t.Run("disabled during top up", func(t *testing.T) {
		_, _, token := setupQuotaCache(t)
		require.NoError(t, DB.Model(&token).Updates(map[string]any{
			"status": common.TokenStatusExhausted, "remain_quota": 0,
		}).Error)
		edit, err := GetTokenByIds(token.Id, token.UserId)
		require.NoError(t, err)
		require.NoError(t, DB.Model(&token).Update("status", common.TokenStatusDisabled).Error)
		amount := 5000
		require.NoError(t, edit.UpdateWithQuota(&amount))
		require.NoError(t, DB.First(&token, token.Id).Error)
		assert.Equal(t, 5000, token.RemainQuota)
		assert.Equal(t, common.TokenStatusDisabled, token.Status)
	})
	t.Run("cached positive balance after manual disable", func(t *testing.T) {
		_, _, token := setupQuotaCache(t)
		token.Status = common.TokenStatusExhausted
		require.NoError(t, cacheSetToken(token))
		require.NoError(t, DB.Model(&token).Updates(map[string]any{
			"status": common.TokenStatusDisabled, "accessed_time": 12345,
		}).Error)
		_, err := ValidateUserToken(token.Key)
		assert.ErrorIs(t, err, ErrTokenInvalid)
		require.NoError(t, DB.First(&token, token.Id).Error)
		assert.Equal(t, common.TokenStatusDisabled, token.Status)
		assert.EqualValues(t, 12345, token.AccessedTime)
	})
	t.Run("expired before credit", func(t *testing.T) {
		_, _, token := setupQuotaCache(t)
		common.BatchUpdateEnabled = false
		require.NoError(t, DB.Model(&token).Updates(map[string]any{
			"status": common.TokenStatusExhausted, "remain_quota": 0, "expired_time": 1,
		}).Error)
		require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 500))
		_, err := ValidateUserToken(token.Key)
		assert.ErrorIs(t, err, ErrTokenInvalid)
		require.NoError(t, DB.First(&token, token.Id).Error)
		assert.NotEqual(t, common.TokenStatusEnabled, token.Status)
	})
	t.Run("status update failed after credit", func(t *testing.T) {
		_, _, token := setupQuotaCache(t)
		require.NoError(t, DB.Model(&token).Update("status", common.TokenStatusExhausted).Error)
		require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:fail_restore", func(tx *gorm.DB) {
			if tx.Statement.Table == "tokens" {
				tx.AddError(sql.ErrConnDone)
			}
		}))
		_, err := ValidateUserToken(token.Key)
		require.NoError(t, DB.Callback().Update().Remove("test:fail_restore"))
		require.ErrorIs(t, err, ErrDatabase)
		require.NoError(t, DB.First(&token, token.Id).Error)
		assert.Equal(t, common.TokenStatusExhausted, token.Status)
		recovered, err := ValidateUserToken(token.Key)
		require.NoError(t, err)
		assert.Equal(t, common.TokenStatusEnabled, recovered.Status)
		assert.Equal(t, 11000, recovered.RemainQuota)
	})
}

func TestFinalChargeTokenCacheInvalidationAcrossRestart(t *testing.T) {
	server, user, token := setupQuotaCache(t)
	other := Token{Id: token.Id + 1, UserId: user.Id, Key: "second-quota-key", RemainQuota: 3000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, other.Insert())
	require.NoError(t, cacheSetToken(token))
	require.NoError(t, cacheSetToken(other))
	require.NoError(t, DB.Model(&Token{}).Where("user_id = ?", user.Id).Update("status", common.TokenStatusDisabled).Error)
	server.SetError("ERR temporarily offline")
	require.Error(t, InvalidateUserTokensCache(user.Id))
	require.NoError(t, ShutdownBatchUpdaterWithErr())
	ResetBatchUpdaterForTest()
	server.SetError("")
	require.NoError(t, RecoverBatchUpdateJournal())
	for _, key := range []string{token.Key, other.Key} {
		_, err := ValidateUserToken(key)
		assert.ErrorIs(t, err, ErrTokenInvalid)
	}
}

func TestFinalChargeTokenWriteCommitReplyLost(t *testing.T) {
	for _, operation := range []string{"batch delete", "delete", "disable", "quota edit"} {
		t.Run(operation, func(t *testing.T) {
			server, user, token := setupQuotaCache(t)
			common.BatchUpdateEnabled = false
			require.NoError(t, cacheSetToken(token))
			key := "token:" + common.GenerateHMAC(token.Key)
			require.True(t, server.Exists(key))
			sqlDB, err := DB.DB()
			require.NoError(t, err)
			original := DB
			defer func() { DB = original }()
			DB = original.Session(&gorm.Session{NewDB: true, Context: t.Context()})
			DB.Statement.ConnPool = &ledgerLostReplyPool{sqlDB}
			switch operation {
			case "batch delete":
				_, err = BatchDeleteTokens([]int{token.Id}, user.Id)
			case "delete":
				err = token.Delete()
			case "disable":
				token.Status = common.TokenStatusDisabled
				err = token.SelectUpdate()
			case "quota edit":
				amount := 0
				err = token.UpdateWithQuota(&amount)
			}
			DB = original
			require.ErrorContains(t, err, "commit response lost")
			assert.False(t, server.Exists(key))
			_, err = ValidateUserToken(token.Key)
			assert.ErrorIs(t, err, ErrTokenInvalid)
		})
	}
}

func TestFinalChargeLocalBatchDecreaseSerializesWithSettlement(t *testing.T) {
	_, user, token := setupQuotaCache(t)
	common.RedisEnabled = false
	common.BatchUpdateEnabled = true

	require.NoError(t, DB.Model(&user).UpdateColumn("quota", 10000).Error)
	require.NoError(t, DB.Model(&token).Updates(map[string]any{"remain_quota": 10000, "used_quota": 0}).Error)
	_, err := PreConsumeUserQuota(user.Id, 1000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 1000, false)
	require.NoError(t, err)

	waitJournalPending := func() {
		for {
			quotaJournal.groupMu.Lock()
			ready := quotaJournal.pending != nil
			quotaJournal.groupMu.Unlock()
			if ready {
				return
			}
			runtime.Gosched()
		}
	}

	// 1) Wallet: hold WAL writer while DecreaseUserQuota enters appendQuotaJournal under lockQuotaShard.
	quotaJournal.writer.Lock()
	decUserDone := make(chan error, 1)
	go func() {
		decUserDone <- DecreaseUserQuota(user.Id, 8000, false)
	}()
	waitJournalPending()

	settleUserStarted := make(chan struct{})
	type settleRes struct {
		charged int
		err     error
	}
	settleUserDone := make(chan settleRes, 1)
	go func() {
		close(settleUserStarted)
		c, e := DeductUserQuotaCappedAtOverdraft(user.Id, 15000, 0)
		settleUserDone <- settleRes{c, e}
	}()
	<-settleUserStarted
	runtime.Gosched()
	quotaJournal.writer.Unlock()

	require.NoError(t, <-decUserDone)
	uRes := <-settleUserDone
	require.NoError(t, uRes.err)
	assert.Equal(t, 1000, uRes.charged)

	// 2) Token: hold WAL writer while DecreaseTokenQuota enters appendQuotaJournal under lockQuotaShard.
	quotaJournal.writer.Lock()
	decTokDone := make(chan error, 1)
	go func() {
		decTokDone <- DecreaseTokenQuota(token.Id, token.Key, 8000)
	}()
	waitJournalPending()

	settleTokStarted := make(chan struct{})
	settleTokDone := make(chan settleRes, 1)
	go func() {
		close(settleTokStarted)
		c, e := DeductTokenQuotaCappedAtOverdraft(token.Id, token.Key, 15000, 0, false)
		settleTokDone <- settleRes{c, e}
	}()
	<-settleTokStarted
	runtime.Gosched()
	quotaJournal.writer.Unlock()

	require.NoError(t, <-decTokDone)
	tRes := <-settleTokDone
	require.NoError(t, tRes.err)
	assert.Equal(t, 1000, tRes.charged)

	FlushBatchUpdate()
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Zero(t, user.Quota)
	assert.Zero(t, token.RemainQuota)
}

func TestFinalChargeDuplicateInFlightRefundDeduplicated(t *testing.T) {
	_, user, token := setupQuotaCache(t)
	common.RedisEnabled = false
	common.BatchUpdateEnabled = true

	_, err := PreConsumeUserQuota(user.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 8000, false)
	require.NoError(t, err)
	FlushBatchUpdate()

	refund := NewQuotaRefund(user.Id, 4000, token.Id, token.Key, 4000)
	batchUpdaterShutDown.Store(true)
	var blockDB atomic.Bool
	blockDB.Store(true)
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("test:fail_direct_refund", func(tx *gorm.DB) {
		if blockDB.Load() {
			tx.AddError(sql.ErrConnDone)
		}
	}))
	t.Cleanup(func() {
		blockDB.Store(false)
		batchUpdaterShutDown.Store(false)
		_ = DB.Callback().Create().Remove("test:fail_direct_refund")
	})

	require.Error(t, refund.Apply())

	batchUpdaterShutDown.Store(false)
	_ = RecoverBatchUpdateJournal()
	blockDB.Store(false)
	require.NoError(t, refund.Apply())

	available, err := GetUserQuota(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, 7000, available)

	_, err = PreConsumeUserQuota(user.Id, 8000)
	require.ErrorIs(t, err, ErrInsufficientUserQuota)
	_, err = PreConsumeUserQuota(user.Id, 7000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 7000, false)
	require.NoError(t, err)

	FlushBatchUpdate()
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Zero(t, user.Quota)
	assert.Zero(t, token.RemainQuota)
}

func TestFinalChargeUserWriteCommitReplyLost(t *testing.T) {
	for _, operation := range []string{"delete", "hard delete", "disable", "edit group", "update setting", "bind email", "clear email"} {
		t.Run(operation, func(t *testing.T) {
			server, user, token := setupQuotaCache(t)
			require.NoError(t, DB.AutoMigrate(&TwoFABackupCode{}, &TwoFA{}, &PasskeyCredential{}, &UserOAuthBinding{}))
			common.BatchUpdateEnabled = false
			if operation == "clear email" {
				require.NoError(t, DB.Model(&user).Update("email", "old@example.org").Error)
			}
			require.NoError(t, populateUserBaseCache(user.ToBaseUser()))
			require.NoError(t, cacheSetToken(token))
			userKey := getUserCacheKey(user.Id)
			tokenKey := "token:" + common.GenerateHMAC(token.Key)
			require.True(t, server.Exists(userKey))
			require.True(t, server.Exists(tokenKey))

			sqlDB, err := DB.DB()
			require.NoError(t, err)
			original := DB
			defer func() { DB = original }()
			DB = original.Session(&gorm.Session{NewDB: true, Context: t.Context()})
			DB.Statement.ConnPool = &ledgerLostReplyPool{sqlDB}

			switch operation {
			case "delete":
				err = user.Delete()
			case "hard delete":
				err = user.HardDelete()
			case "disable":
				user.Status = common.UserStatusDisabled
				err = user.Update(false)
			case "edit group":
				user.Group = "restricted"
				err = user.Edit(false)
			case "update setting":
				err = UpdateUserSetting(user.Id, dto.UserSetting{BillingPreference: "wallet_only"})
			case "bind email":
				err = BindEmailToUser(&user, "updated@example.org")
			case "clear email":
				err = user.ClearBinding("email")
			}
			DB = original
			require.ErrorContains(t, err, "commit response lost")
			assert.False(t, server.Exists(userKey))
			assert.False(t, server.Exists(tokenKey))

			switch operation {
			case "delete":
				_, err = GetUserCache(user.Id)
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			case "hard delete":
				_, err = GetUserCache(user.Id)
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
				_, err = ValidateUserToken(token.Key)
				assert.ErrorIs(t, err, ErrTokenInvalid)
			case "disable":
				cached, cacheErr := GetUserCache(user.Id)
				require.NoError(t, cacheErr)
				assert.Equal(t, common.UserStatusDisabled, cached.Status)
			case "edit group":
				cached, cacheErr := GetUserCache(user.Id)
				require.NoError(t, cacheErr)
				assert.Equal(t, "restricted", cached.Group)
			case "update setting":
				cached, cacheErr := GetUserCache(user.Id)
				require.NoError(t, cacheErr)
				assert.Equal(t, "wallet_only", cached.GetSetting().BillingPreference)
			case "bind email", "clear email":
				cached, cacheErr := GetUserCache(user.Id)
				require.NoError(t, cacheErr)
				if operation == "bind email" {
					assert.Equal(t, "updated@example.org", cached.Email)
				} else {
					assert.Empty(t, cached.Email)
				}
			}
		})
	}
}

func TestFinalChargeDirectUserFieldReadsDoNotOverwriteNewerCache(t *testing.T) {
	server, user, _ := setupQuotaCache(t)
	common.BatchUpdateEnabled = false
	require.NoError(t, DB.Model(&user).UpdateColumn("group", "vip").Error)
	user.Group = "vip"
	user.SetSetting(dto.UserSetting{BillingPreference: "subscription_only"})
	require.NoError(t, DB.Model(&user).UpdateColumn("setting", user.Setting).Error)

	group, err := GetUserGroup(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "vip", group)
	setting, err := GetUserSetting(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "subscription_only", setting.BillingPreference)
	name, err := GetUsernameById(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, user.Username, name)

	// Force-DB reads must not create or mutate the user hash behind BeginQuotaCacheFill's back.
	assert.False(t, server.Exists(getUserCacheKey(user.Id)))

	user.Group = "default"
	require.NoError(t, user.Edit(false))
	require.NoError(t, UpdateUserSetting(user.Id, dto.UserSetting{BillingPreference: "wallet_only"}))

	cached, err := GetUserCache(user.Id)
	require.NoError(t, err)
	assert.Equal(t, "default", cached.Group)
	assert.Equal(t, "wallet_only", cached.GetSetting().BillingPreference)
}
