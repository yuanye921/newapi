package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The child exits before a scheduled flush. No shutdown callbacks run.
func TestQuotaProcessExitBeforeFlush(t *testing.T) {
	dir := os.Getenv("NEW_API_TEST_QUOTA_PROCESS_DIR")
	child := dir != ""
	if !child {
		dir = t.TempDir()
		t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(dir, "billing.json"))
		binary, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.Command(binary, "-test.run=^TestQuotaProcessExitBeforeFlush$")
		cmd.Env = append(os.Environ(), "NEW_API_TEST_QUOTA_PROCESS_DIR="+dir)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "ledger.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	prev, redis, batch := DB, common.RedisEnabled, common.BatchUpdateEnabled
	DB, common.RedisEnabled, common.BatchUpdateEnabled = db, false, true
	ResetBatchUpdaterForTest()
	t.Cleanup(func() {
		ResetBatchUpdaterForTest()
		DB, common.RedisEnabled, common.BatchUpdateEnabled = prev, redis, batch
		require.NoError(t, sqlDB.Close())
	})
	user := User{Id: 901, Username: "restart", Quota: 10000}
	token := Token{Id: 902, UserId: user.Id, Key: "restart-token", Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1}
	channel := Channel{Id: 903, Name: "restart", Key: "local"}
	if child {
		require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Channel{}))
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Create(&token).Error)
		require.NoError(t, db.Create(&channel).Error)
		_, err = PreConsumeUserQuota(user.Id, 8000)
		require.NoError(t, err)
		_, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 8000, false)
		require.NoError(t, err)
		require.NoError(t, IncreaseUserQuota(user.Id, 1000, false))
		require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 1000))
		UpdateUserUsedQuotaAndRequestCount(user.Id, 7000)
		UpdateChannelUsedQuota(channel.Id, 7000)
		os.Exit(0) // Bypass t.Cleanup as well as the application's shutdown path.
	}
	for range 2 {
		require.NoError(t, RecoverBatchUpdateJournal())
		require.NoError(t, db.First(&user, user.Id).Error)
		require.NoError(t, db.First(&token, token.Id).Error)
		require.NoError(t, db.First(&channel, channel.Id).Error)
		assert.Equal(t, 3000, user.Quota)
		assert.Equal(t, 7000, user.UsedQuota)
		assert.Equal(t, 1, user.RequestCount)
		assert.Equal(t, 3000, token.RemainQuota)
		assert.Equal(t, 7000, token.UsedQuota)
		assert.EqualValues(t, 7000, channel.UsedQuota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	}
}

func TestBatchRejectsRestoredRedisSnapshot(t *testing.T) {
	for _, token := range []bool{false, true} {
		t.Run(fmt.Sprintf("token=%t", token), func(t *testing.T) {
			server, u, tk := setupQuotaCache(t)
			reserve := func(amount int) (int, error) {
				if token {
					return PreConsumeTokenRemainQuota(tk.Id, tk.Key, amount, false)
				}
				return PreConsumeUserQuota(u.Id, amount)
			}
			_, err := reserve(1000)
			require.NoError(t, err)
			FlushBatchUpdate()
			key := getUserCacheKey(u.Id)
			if token {
				key = "token:" + common.GenerateHMAC(tk.Key)
			}
			snapshot, err := common.RDB.HGetAll(t.Context(), key).Result()
			require.NoError(t, err)
			require.NotEmpty(t, snapshot)
			_, err = reserve(8000)
			require.NoError(t, err)
			// Simulate failover to a lagging replica. The client has seen no Redis errors.
			server.Del(key)
			require.NoError(t, common.RDB.HSet(t.Context(), key, snapshot).Err())
			_, err = reserve(8000)
			require.Error(t, err)
			FlushBatchUpdate()
			if token {
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Equal(t, 2000, tk.RemainQuota)
			} else {
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Equal(t, 2000, u.Quota)
			}
		})
	}
}

func TestParallelBatchReservationDuringRedisOutage(t *testing.T) {
	for _, token := range []bool{false, true} {
		t.Run(fmt.Sprintf("token=%t", token), func(t *testing.T) {
			server, u, tk := setupQuotaCache(t)
			reserve := func() error {
				if token {
					_, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 1000, false)
					return err
				}
				_, err := PreConsumeUserQuota(u.Id, 1000)
				return err
			}
			require.NoError(t, reserve())
			// Two waves share one 11,000 balance, across a cache failure and recovery.
			for _, offline := range []bool{true, false} {
				if offline {
					server.SetError("ERR offline")
				} else {
					server.SetError("")
				}
				start := make(chan struct{})
				results := make(chan error, 8)
				for range cap(results) {
					go func() { <-start; results <- reserve() }()
				}
				close(start)
				success := 0
				for range cap(results) {
					if err := <-results; err == nil {
						success++
					} else if token {
						assert.ErrorIs(t, err, ErrInsufficientTokenQuota)
					} else {
						assert.ErrorIs(t, err, ErrInsufficientUserQuota)
					}
				}
				if offline {
					assert.Equal(t, 8, success)
				} else {
					assert.Equal(t, 2, success)
				}
			}
			ResetBatchUpdaterForTest()
			require.NoError(t, RecoverBatchUpdateJournal())
			if token {
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Zero(t, tk.RemainQuota)
				assert.Equal(t, 11000, tk.UsedQuota)
			} else {
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Zero(t, u.Quota)
			}
		})
	}
}

func TestQuotaJournalRejectsUnavailableStorageAndMissingAccount(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	_, err := ReserveUserQuotaWithOverdraft(912, 1000, 25000)
	assert.Error(t, err)
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(blocked, []byte("occupied"), 0600))
	t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(blocked, "journal.json"))
	_, err = PreConsumeUserQuota(u.Id, 1000)
	assert.Error(t, err)
	assert.True(t, GetBatchUpdateHealth().HasError)
	assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	balance, err := GetUserQuota(u.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 11000, balance)
}

func TestQuotaJournalTornTail(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	ResetBatchUpdaterForTest()
	paths := discoverBatchJournalFiles(getBatchJournalPath())
	require.Len(t, paths, 1)
	file, err := os.OpenFile(paths[0], os.O_WRONLY|os.O_APPEND, 0600)
	require.NoError(t, err)
	_, err = file.WriteString("abc123")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	for range 2 {
		ResetBatchUpdaterForTest()
		require.Error(t, RecoverBatchUpdateJournal())
		assert.FileExists(t, paths[0])
		require.NoError(t, DB.First(&u, u.Id).Error)
		assert.Equal(t, 3000, u.Quota)
		assert.True(t, GetBatchUpdateHealth().HasError)
	}
}

func TestStaleUnlimitedFlagCannotBypassTokenLimit(t *testing.T) {
	_, _, tk := setupQuotaCache(t)
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	_, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 12000, true)
	assert.ErrorIs(t, err, ErrInsufficientTokenQuota)
	require.NoError(t, DB.First(&tk, tk.Id).Error)
	assert.Equal(t, 11000, tk.RemainQuota)
	assert.Zero(t, tk.UsedQuota)
}

func TestShutdownReservationDuringLastWrite(t *testing.T) {
	for _, token := range []bool{false, true} {
		t.Run(fmt.Sprintf("token=%t", token), func(t *testing.T) {
			_, u, tk := setupQuotaCache(t)
			common.RedisEnabled = false
			reserve := func() error {
				if token {
					_, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
					return err
				}
				_, err := PreConsumeUserQuota(u.Id, 8000)
				return err
			}
			require.NoError(t, reserve())
			ensureBatchIdempotencyReady(DB)
			var lateErr error
			ran := false
			require.NoError(t, DB.Callback().Update().Before("gorm:begin_transaction").Register("test:late_reservation", func(tx *gorm.DB) {
				if ran {
					return
				}
				ran = true
				lateErr = reserve()
			}))
			err := ShutdownBatchUpdaterWithErr()
			require.NoError(t, DB.Callback().Update().Remove("test:late_reservation"))
			require.NoError(t, err)
			require.True(t, ran)
			assert.Error(t, lateErr)
			if token {
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Equal(t, 3000, tk.RemainQuota)
			} else {
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Equal(t, 3000, u.Quota)
			}
		})
	}
}

func TestQuotaJournalReplaysRefundWithBatchingDisabled(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	require.NoError(t, RefundQuotaHold(u.Id, 8000, tk.Id, tk.Key, 8000))
	common.BatchUpdateEnabled = false
	for range 2 {
		ResetBatchUpdaterForTest()
		require.NoError(t, RecoverBatchUpdateJournal())
		require.NoError(t, DB.First(&u, u.Id).Error)
		require.NoError(t, DB.First(&tk, tk.Id).Error)
		assert.Equal(t, 11000, u.Quota)
		assert.Equal(t, 11000, tk.RemainQuota)
		assert.Zero(t, tk.UsedQuota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	}
}

func TestMultiNodeClusterBatchReserveSharesRedisBalanceWithoutSQLThrash(t *testing.T) {
	if peerDB := os.Getenv("NEW_API_TEST_CLUSTER_PEER_DB"); peerDB != "" {
		peerRedis := os.Getenv("NEW_API_TEST_CLUSTER_PEER_REDIS")
		common.CryptoSecret = "shared-cluster-secret"
		db, err := gorm.Open(sqlite.Open(peerDB+"?_busy_timeout=5000"), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		defer sqlDB.Close()

		rdb := redis.NewClient(&redis.Options{Addr: peerRedis, MaxRetries: -1})
		defer rdb.Close()

		t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(t.TempDir(), "peer_journal.json"))
		DB = db
		common.RDB = rdb
		common.RedisEnabled = true
		common.BatchUpdateEnabled = true
		ResetBatchUpdaterForTest()

		if os.Getenv("NEW_API_TEST_CLUSTER_COLD") != "" {
			_, err = PreConsumeUserQuota(921, 8000)
			assert.ErrorIs(t, err, ErrInsufficientUserQuota)
			_, err = PreConsumeTokenRemainQuota(922, "cluster-shared-token", 8000, false)
			assert.ErrorIs(t, err, ErrInsufficientTokenQuota)
			FlushBatchUpdate()
			return
		}

		remU, err := PreConsumeUserQuota(921, 1000)
		require.NoError(t, err)
		assert.Equal(t, 1000, remU)
		remT, err := PreConsumeTokenRemainQuota(922, "cluster-shared-token", 1000, false)
		require.NoError(t, err)
		assert.Equal(t, 1000, remT)

		_, err = PreConsumeUserQuota(921, 8000)
		require.ErrorIs(t, err, ErrInsufficientUserQuota)
		_, err = PreConsumeTokenRemainQuota(922, "cluster-shared-token", 8000, false)
		require.ErrorIs(t, err, ErrInsufficientTokenQuota)

		FlushBatchUpdate()
		return
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cluster.db")
	db, err := gorm.Open(sqlite.Open(dbPath+"?_busy_timeout=5000"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})

	prevDB, prevRDB, prevRedis, prevBatch, prevSecret := DB, common.RDB, common.RedisEnabled, common.BatchUpdateEnabled, common.CryptoSecret
	common.CryptoSecret = "shared-cluster-secret"
	DB, common.RDB, common.RedisEnabled, common.BatchUpdateEnabled = db, rdb, true, true
	t.Setenv("BATCH_UPDATE_JOURNAL_PATH", filepath.Join(dir, "nodeA_journal.json"))
	ResetBatchUpdaterForTest()
	t.Cleanup(func() {
		ResetBatchUpdaterForTest()
		DB, common.RDB, common.RedisEnabled, common.BatchUpdateEnabled, common.CryptoSecret = prevDB, prevRDB, prevRedis, prevBatch, prevSecret
		_ = rdb.Close()
		_ = sqlDB.Close()
	})

	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &BatchUpdateRecord{}, &BatchDirtyCacheRecord{}))
	u := User{Id: 921, Username: "cluster_u", AffCode: "c921", Quota: 10000, Status: common.UserStatusEnabled}
	tk := Token{Id: 922, UserId: 921, Key: "cluster-shared-token", Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Create(&tk).Error)

	_, err = PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)

	exe, err := os.Executable()
	require.NoError(t, err)
	for _, mode := range []string{"expired", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			mr.FlushAll()
			if mode == "unavailable" {
				mr.SetError("ERR unavailable")
				defer mr.SetError("")
			}
			cmd := exec.Command(exe, "-test.run=^TestMultiNodeClusterBatchReserveSharesRedisBalanceWithoutSQLThrash$")
			cmd.Env = append(os.Environ(), "NEW_API_TEST_CLUSTER_PEER_DB="+dbPath, "NEW_API_TEST_CLUSTER_PEER_REDIS="+mr.Addr(), "NEW_API_TEST_CLUSTER_COLD="+mode)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
		})
	}
	cmd := exec.Command(exe, "-test.run=^TestMultiNodeClusterBatchReserveSharesRedisBalanceWithoutSQLThrash$")
	cmd.Env = append(os.Environ(),
		"NEW_API_TEST_CLUSTER_PEER_DB="+dbPath,
		"NEW_API_TEST_CLUSTER_PEER_REDIS="+mr.Addr(),
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	// Warm concurrent reserves on the remaining 1,000 balance must not read SQL or delete the hash. Shared holds still write SQL.
	var sqlReads atomic.Int64
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:no_warm_sql_reads", func(tx *gorm.DB) {
		sqlReads.Add(1)
	}))
	const workers = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	var approved atomic.Int32
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			<-start
			if _, rErr := PreConsumeUserQuota(u.Id, 200); rErr == nil {
				approved.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	require.NoError(t, db.Callback().Query().Remove("test:no_warm_sql_reads"))
	assert.Equal(t, int32(5), approved.Load())
	assert.Zero(t, sqlReads.Load())
	assert.Equal(t, int64(1), common.RDB.Exists(t.Context(), getUserCacheKey(u.Id)).Val())

	FlushBatchUpdate()
	require.NoError(t, db.First(&u, u.Id).Error)
	require.NoError(t, db.First(&tk, tk.Id).Error)
	assert.Zero(t, u.Quota)
	assert.Equal(t, 1000, tk.RemainQuota)
}

func TestRevokedEntitiesSecretRotationAndShutdownRefundSidecar(t *testing.T) {
	server, u, tk := setupQuotaCache(t)
	prevSecret := common.CryptoSecret
	t.Cleanup(func() { common.CryptoSecret = prevSecret })

	// 1) Deleted token and disabled user must not remain usable if Redis blips during revocation.
	common.BatchUpdateEnabled = false
	_, err := GetUserCache(u.Id)
	require.NoError(t, err)
	_, err = PreConsumeUserQuota(u.Id, 1000)
	require.NoError(t, err)
	_, err = ValidateUserToken(tk.Key)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 1000, false)
	require.NoError(t, err)

	server.SetError("ERR transient redis outage")
	require.NoError(t, tk.Delete())
	require.NoError(t, DB.Model(&User{}).Where("id = ?", u.Id).Update("status", common.UserStatusDisabled).Error)
	_ = InvalidateUserCache(u.Id)
	server.SetError("")

	_, valErr := ValidateUserToken(tk.Key)
	assert.ErrorIs(t, valErr, ErrTokenInvalid)
	cachedUser, uErr := GetUserCache(u.Id)
	require.NoError(t, uErr)
	assert.Equal(t, common.UserStatusDisabled, cachedUser.Status)

	// 2) Rotating CryptoSecret across restarts must still purge stale user:* quota hashes on corrupt .dirty_cache.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", u.Id).Updates(map[string]any{"status": common.UserStatusEnabled, "quota": 10000}).Error)
	common.CryptoSecret = "boot-secret-1"
	_, err = GetUserCache(u.Id)
	require.NoError(t, err)
	_, err = PreConsumeUserQuota(u.Id, 1000)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", u.Id).Update("quota", 2000).Error)
	require.NoError(t, os.WriteFile(getRedisDirtyJournalPath(), []byte("{corrupt"), 0600))

	ResetBatchUpdaterForTest()
	common.CryptoSecret = "boot-secret-2"
	require.Error(t, RecoverBatchUpdateJournal())
	assert.False(t, server.Exists(getUserCacheKey(u.Id)))

	require.NoError(t, os.Remove(getRedisDirtyJournalPath()))
	ResetBatchUpdaterForTest()
	require.NoError(t, RecoverBatchUpdateJournal())
	liveQuota, qErr := GetUserQuota(u.Id, false)
	require.NoError(t, qErr)
	assert.Equal(t, 2000, liveQuota)

	// 3) Transient direct-DB refund sidecar created after shutdown closes admission is replayed before shutdown exits.
	common.RedisEnabled = false
	common.BatchUpdateEnabled = true
	ResetBatchUpdaterForTest()
	u2 := User{Id: 925, Username: "shutdown_refund_925", AffCode: "sr925", Quota: 3000, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&u2).Error)
	batchUpdaterShutDown.Store(true)
	failOnce := atomic.Bool{}
	failOnce.Store(true)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:transient_shutdown_refund", func(tx *gorm.DB) {
		if failOnce.CompareAndSwap(true, false) {
			tx.AddError(errors.New("transient lock"))
		}
	}))
	refundErr := RefundQuotaHold(u2.Id, 7000, 0, "", 0)
	require.NoError(t, DB.Callback().Update().Remove("test:transient_shutdown_refund"))
	require.Error(t, refundErr)
	require.NoError(t, ShutdownBatchUpdaterWithErr())
	require.NoError(t, DB.First(&u2, u2.Id).Error)
	assert.Equal(t, 10000, u2.Quota)
}

func TestDirectShutdownFinishesPendingRefund(t *testing.T) {
	setupUserUpdateTestState(t)
	u := User{Id: 938, Username: "direct-shutdown", Quota: 3000, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:failed_direct", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(errors.New("transient failure"))
		}
	}))
	refundErr := RefundQuotaHold(u.Id, 7000, 0, "", 0)
	require.NoError(t, DB.Callback().Update().Remove("test:failed_direct"))
	require.Error(t, refundErr)
	require.NoError(t, ShutdownBatchUpdaterWithErr())
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 10000, u.Quota)
	ResetBatchUpdaterForTest()
	require.NoError(t, RecoverBatchUpdateJournal())
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 10000, u.Quota)
}

func TestSharedQuotaRecoveryAfterInterruptedTransaction(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 2000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 2000, false)
	require.NoError(t, err)
	// Interrupt the next pair of transactions after the local write, before
	// the database can commit either the refund or the additional debit.
	require.NoError(t, appendQuotaJournal(BatchUpdateTypeUserQuota, u.Id, 1500))
	require.NoError(t, appendQuotaJournal(BatchUpdateTypeTokenQuota, tk.Id, -3000))
	for range 2 {
		ResetBatchUpdaterForTest()
		require.NoError(t, RecoverBatchUpdateJournal())
		require.NoError(t, DB.First(&u, u.Id).Error)
		require.NoError(t, DB.First(&tk, tk.Id).Error)
		assert.Equal(t, 9000, u.Quota)
		assert.Equal(t, 9000, tk.RemainQuota)
		assert.Equal(t, 2000, tk.UsedQuota)
		assert.Zero(t, u.BatchReserved)
		assert.Zero(t, tk.BatchReserved)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	}
}

func TestSharedQuotaCappedChargeAfterStaleCache(t *testing.T) {
	server, u, tk := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 1000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 1000, false)
	require.NoError(t, err)
	FlushBatchUpdate()
	keys := []string{getUserCacheKey(u.Id), "token:" + common.GenerateHMAC(tk.Key)}
	snapshots := make(map[string]map[string]string)
	for _, key := range keys {
		snapshots[key], err = common.RDB.HGetAll(t.Context(), key).Result()
		require.NoError(t, err)
		require.NotEmpty(t, snapshots[key])
	}
	_, err = PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	for _, key := range keys {
		// A fresh node has no local history of the previous Redis primary.
		common.ForgetQuotaHashProgress(key)
		server.Del(key)
		require.NoError(t, common.RDB.HSet(t.Context(), key, snapshots[key]).Err())
	}
	wallet, err := DeductUserQuotaCappedAtOverdraft(u.Id, 8000, 0)
	require.NoError(t, err)
	token, err := DeductTokenQuotaCappedAtOverdraft(tk.Id, tk.Key, 8000, 0, false)
	require.NoError(t, err)
	assert.Equal(t, 2000, wallet)
	assert.Equal(t, 2000, token)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&u, u.Id).Error)
	require.NoError(t, DB.First(&tk, tk.Id).Error)
	assert.Zero(t, u.Quota)
	assert.Zero(t, tk.RemainQuota)
	assert.Equal(t, 11000, tk.UsedQuota)
}

func TestSharedQuotaRefundAvailableBeforeFlush(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	require.NoError(t, RefundQuotaHold(u.Id, 8000, tk.Id, tk.Key, 8000))
	_, err = PreConsumeUserQuota(u.Id, 11000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 11000, false)
	require.NoError(t, err)
	ResetBatchUpdaterForTest()
	require.NoError(t, RecoverBatchUpdateJournal())
	require.NoError(t, DB.First(&u, u.Id).Error)
	require.NoError(t, DB.First(&tk, tk.Id).Error)
	assert.Zero(t, u.Quota)
	assert.Zero(t, tk.RemainQuota)
	assert.Equal(t, 11000, tk.UsedQuota)
}

func TestSharedQuotaFirstDebitDuringOutage(t *testing.T) {
	for _, scope := range []string{"wallet", "token"} {
		t.Run(scope, func(t *testing.T) {
			server, u, tk := setupQuotaCache(t)
			require.NoError(t, populateUserBaseCache(u.ToBaseUser()))
			require.NoError(t, cacheSetTokenPreserveQuota(tk))
			reserve := func() error {
				if scope == "token" {
					_, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
					return err
				}
				_, err := PreConsumeUserQuota(u.Id, 8000)
				return err
			}
			var secondErr error
			common.RDB.AddHook(&quotaAfterDebitHook{afterDebit: func() {
				server.SetError("ERR connection lost after first debit")
				defer server.SetError("")
				secondErr = reserve()
			}})
			require.NoError(t, reserve())
			FlushBatchUpdate()
			if scope == "token" {
				assert.ErrorIs(t, secondErr, ErrInsufficientTokenQuota)
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Equal(t, 3000, tk.RemainQuota)
			} else {
				assert.ErrorIs(t, secondErr, ErrInsufficientUserQuota)
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Equal(t, 3000, u.Quota)
			}
		})
	}
}

// Commit actually updates SQLite but the simulated driver loses the reply.
type ledgerLostReplyPool struct{ *sql.DB }
type ledgerLostReplyTx struct{ *sql.Tx }

func (p ledgerLostReplyPool) GetDBConn() (*sql.DB, error) { return p.DB, nil }
func (p ledgerLostReplyPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &ledgerLostReplyTx{tx}, nil
}
func (tx ledgerLostReplyTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return errors.New("commit response lost")
}

func TestLedgerCommitReplyLost(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 2000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 2000, false)
	require.NoError(t, err)
	sqlDB, err := DB.DB()
	require.NoError(t, err)
	original := DB
	func() {
		DB = original.Session(&gorm.Session{NewDB: true, Context: t.Context()})
		DB.Statement.ConnPool = &ledgerLostReplyPool{sqlDB}
		defer func() { DB = original }()
		_, err = PreConsumeUserQuota(u.Id, 3000)
		require.NoError(t, err)
		_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 3000, false)
		require.NoError(t, err)
	}()
	require.NoError(t, SaveBatchUpdateJournal())
	for range 2 {
		ResetBatchUpdaterForTest()
		require.NoError(t, RecoverBatchUpdateJournal())
		require.NoError(t, DB.First(&u, u.Id).Error)
		require.NoError(t, DB.First(&tk, tk.Id).Error)
		assert.Equal(t, 6000, u.Quota)
		assert.Equal(t, 6000, tk.RemainQuota)
		assert.Equal(t, 5000, tk.UsedQuota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
		assert.Zero(t, u.BatchReserved)
		assert.Zero(t, tk.BatchReserved)
	}
}

func TestLedgerPeerRefundAndLocalHold(t *testing.T) {
	server, u, tk := setupQuotaCache(t)
	require.NoError(t, DB.Model(&u).Update("quota", 2000).Error)
	require.NoError(t, DB.Model(&tk).Updates(map[string]any{"remain_quota": 2000, "used_quota": 9000}).Error)
	require.NoError(t, IncreaseUserQuota(u.Id, 7000, false))
	require.NoError(t, IncreaseTokenQuota(tk.Id, tk.Key, 7000))
	// A fresh node sees the peer's hold rows, but has no local changes.
	ResetBatchUpdaterForTest()
	server.FlushAll()
	_, err := PreConsumeUserQuota(u.Id, 5000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 5000, false)
	require.NoError(t, err)
	server.FlushAll()
	balance, err := GetUserCache(u.Id)
	require.NoError(t, err)
	assert.Equal(t, 4000, balance.Quota)
	token, err := ValidateUserToken(tk.Key)
	require.NoError(t, err)
	assert.Equal(t, 4000, token.RemainQuota)
	assert.Equal(t, 7000, token.UsedQuota)
	// A Lua reservation waiting to reach SQL still reduces the net amount.
	require.True(t, addUserInFlightRedisHold(u.Id, 2000))
	require.True(t, addTokenInFlightRedisHold(tk.Id, 2000))
	available, err := readConsistentUserQuotaSnapshotForReserve(u.Id)
	require.NoError(t, err)
	assert.Equal(t, 2000, available)
	_, available, _, err = readConsistentTokenSnapshotForReserve(tk.Id)
	require.NoError(t, err)
	assert.Equal(t, 2000, available)
	releaseUserInFlightRedisHold(u.Id, 2000)
	releaseTokenInFlightRedisHold(tk.Id, 2000)
	ResetBatchUpdaterForTest()
	require.NoError(t, RecoverBatchUpdateJournal())
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 4000, u.Quota)
}

func TestLedgerOrphanWithoutFiles(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	ResetBatchUpdaterForTest()
	files := discoverBatchJournalFiles(getBatchJournalPath())
	require.NotEmpty(t, files)
	for _, file := range files {
		require.Equal(t, filepath.Dir(getBatchJournalPath()), filepath.Dir(file))
		require.NoError(t, os.Remove(file))
	}
	require.NoError(t, DB.Model(&BatchQuotaHold{}).Where("target_id IN ?", []int{u.Id, tk.Id}).UpdateColumn("created_at", common.GetTimestamp()-86400).Error)
	for range 2 {
		require.NoError(t, RecoverBatchUpdateJournal())
		require.NoError(t, DB.First(&u, u.Id).Error)
		require.NoError(t, DB.First(&tk, tk.Id).Error)
		assert.Equal(t, 3000, u.Quota)
		assert.Equal(t, 3000, tk.RemainQuota)
		assert.Equal(t, 8000, tk.UsedQuota)
		assert.Zero(t, u.BatchReserved)
		assert.Zero(t, tk.BatchReserved)
	}
}

func TestLedgerListsAndAdminOverride(t *testing.T) {
	server, u, tk := setupQuotaCache(t)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	require.NoError(t, RefundQuotaHold(u.Id, 8000, tk.Id, tk.Key, 8000))
	got, err := GetUserById(u.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 11000, got.Quota)
	list, _, err := GetAllUsers(&common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, 11000, list[0].Quota)
	list, _, err = SearchUsers(u.Username, "", nil, nil, 0, 10)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, 11000, list[0].Quota)
	tokens, err := GetAllUserTokens(u.Id, 0, 10)
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	assert.Equal(t, 11000, tokens[0].RemainQuota)
	assert.Zero(t, tokens[0].UsedQuota)
	tokens, _, err = SearchUserTokens(u.Id, "", "", 0, 10)
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	assert.Equal(t, 11000, tokens[0].RemainQuota)
	assert.Zero(t, tokens[0].UsedQuota)
	_, err = PreConsumeUserQuota(u.Id, 3000)
	require.NoError(t, err)
	require.NoError(t, OverrideUserQuota(u.Id, 17000))
	assert.False(t, server.Exists(getUserCacheKey(u.Id)))
	FlushBatchUpdate()
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 17000, u.Quota)
}

func TestLedgerPeerCacheFillDuringCredit(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			server, u, tk := setupQuotaCache(t)
			common.BatchUpdateEnabled = batch
			require.NoError(t, populateUserBaseCache(u.ToBaseUser()))
			require.NoError(t, cacheSetTokenPreserveQuota(tk))
			// A peer has already rebuilt the hash using the updated SQL row.
			for _, key := range []string{getUserCacheKey(u.Id), "token:" + common.GenerateHMAC(tk.Key)} {
				server.HSet(key, "_seq", "peer:8")
			}
			server.HSet(getUserCacheKey(u.Id), "Quota", "15000")
			server.HSet("token:"+common.GenerateHMAC(tk.Key), "RemainQuota", "15000")
			require.NoError(t, IncreaseUserQuota(u.Id, 4000, false))
			require.NoError(t, IncreaseTokenQuota(tk.Id, tk.Key, 4000))
			wallet, err := GetUserCache(u.Id)
			require.NoError(t, err)
			token, err := ValidateUserToken(tk.Key)
			require.NoError(t, err)
			assert.Equal(t, 15000, wallet.Quota)
			assert.Equal(t, 15000, token.RemainQuota)
			FlushBatchUpdate()
		})
	}
}

func TestLedgerMigrationOnWorker(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "worker.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	for _, table := range []string{"users", "tokens"} {
		require.NoError(t, db.Exec("CREATE TABLE "+table+" (id integer primary key)").Error)
		require.NoError(t, db.Table(table).Create(map[string]any{"id": 1}).Error)
	}
	require.NoError(t, ensureBatchIdempotencyReady(db))
	for _, table := range []string{"users", "tokens"} {
		var held int64
		require.NoError(t, db.Table(table).Select("batch_reserved").Where("id = ?", 1).Scan(&held).Error)
		assert.Zero(t, held)
	}
}
