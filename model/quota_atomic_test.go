package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPreConsumeUserQuotaPreventsConcurrentOverdraft(t *testing.T) {
	modes := []struct {
		name         string
		batchEnabled bool
	}{
		{name: "direct_db_conditional_update", batchEnabled: false},
		{name: "in_memory_batch_update", batchEnabled: true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			setupUserUpdateTestState(t)
			common.BatchUpdateEnabled = mode.batchEnabled

			user := User{
				Id:       101,
				Username: "concurrent-wallet-user",
				Password: "password",
				Status:   common.UserStatusEnabled,
				Quota:    10000,
			}
			require.NoError(t, DB.Create(&user).Error)

			const workers = 8
			const perRequest = 4000
			var succeeded atomic.Int32
			var insufficient atomic.Int32

			var wg sync.WaitGroup
			startGate := make(chan struct{})
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-startGate
					_, err := PreConsumeUserQuota(user.Id, perRequest)
					if err == nil {
						succeeded.Add(1)
					} else if errors.Is(err, ErrInsufficientUserQuota) {
						insufficient.Add(1)
					} else {
						t.Errorf("unexpected error: %v", err)
					}
				}()
			}
			close(startGate)
			wg.Wait()

			if mode.batchEnabled {
				FlushBatchUpdate()
			}

			assert.Equal(t, int32(2), succeeded.Load())
			assert.Equal(t, int32(6), insufficient.Load())

			finalUser, err := GetUserById(user.Id, true)
			require.NoError(t, err)
			assert.Equal(t, 2000, finalUser.Quota)
		})
	}
}

func TestPreConsumeTokenRemainQuotaPreventsConcurrentOverdraft(t *testing.T) {
	setupUserUpdateTestState(t)
	require.NoError(t, DB.Exec("DELETE FROM tokens").Error)

	limitedToken := Token{
		Id:             201,
		UserId:         1,
		Key:            "limitedtokenkey0000000000000000000000001",
		Name:           "limited-key",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    9000,
		UsedQuota:      0,
		UnlimitedQuota: false,
	}
	require.NoError(t, DB.Create(&limitedToken).Error)

	const workers = 6
	const perRequest = 4000
	var succeeded atomic.Int32
	var insufficient atomic.Int32

	var wg sync.WaitGroup
	startGate := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startGate
			_, err := PreConsumeTokenRemainQuota(limitedToken.Id, limitedToken.Key, perRequest, false)
			if err == nil {
				succeeded.Add(1)
			} else if errors.Is(err, ErrInsufficientTokenQuota) {
				insufficient.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(startGate)
	wg.Wait()

	assert.Equal(t, int32(2), succeeded.Load())
	assert.Equal(t, int32(4), insufficient.Load())

	var updated Token
	require.NoError(t, DB.First(&updated, "id = ?", limitedToken.Id).Error)
	assert.Equal(t, 1000, updated.RemainQuota)
	assert.Equal(t, 8000, updated.UsedQuota)

	unlimitedToken := Token{
		Id:             202,
		UserId:         1,
		Key:            "unlimitedtokenkey00000000000000000000002",
		Name:           "unlimited-key",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    0,
		UsedQuota:      0,
		UnlimitedQuota: true,
	}
	require.NoError(t, DB.Create(&unlimitedToken).Error)

	_, err := PreConsumeTokenRemainQuota(unlimitedToken.Id, unlimitedToken.Key, 5000, true)
	require.NoError(t, err)
}

func TestGetTokenByKeyNegativeCachePreventsRepeatedDBMiss(t *testing.T) {
	setupUserUpdateTestState(t)
	require.NoError(t, DB.Exec("DELETE FROM tokens").Error)

	const missingKey = "missingkeynegativecache0000000000000001"
	clearInvalidTokenNegativeCache(missingKey)
	t.Cleanup(func() {
		clearInvalidTokenNegativeCache(missingKey)
	})

	_, err := GetTokenByKey(missingKey, false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.True(t, isInvalidTokenNegativeCached(missingKey))

	newToken := &Token{
		Id:          203,
		UserId:      1,
		Key:         missingKey,
		Name:        "created-after-miss",
		Status:      common.TokenStatusEnabled,
		RemainQuota: 5000,
	}
	require.NoError(t, newToken.Insert())
	assert.False(t, isInvalidTokenNegativeCached(missingKey))

	found, err := GetTokenByKey(missingKey, false)
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, 203, found.Id)
}

func TestBatchLedgerConsistencyIdempotencyAndShutdownJournal(t *testing.T) {
	t.Run("consistent_read_during_concurrent_batch_commit", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 301, Username: "epoch-user-301", Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		flushedMidQuery := false
		require.NoError(t, DB.Callback().Query().After("gorm:after_query").Register("test:mid_query_flush", func(tx *gorm.DB) {
			if flushedMidQuery {
				return
			}
			flushedMidQuery = true
			FlushBatchUpdate()
		}))
		t.Cleanup(func() {
			_ = DB.Callback().Query().Remove("test:mid_query_flush")
		})

		_, err = PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, DB.Callback().Query().Remove("test:mid_query_flush"))
		require.True(t, flushedMidQuery)
		assert.ErrorIs(t, err, ErrInsufficientUserQuota)

		FlushBatchUpdate()
		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
	})

	t.Run("idempotent_batch_record_prevents_double_deduction_on_post_commit_panic", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 302, Username: "panic-after-commit-302", Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		require.NoError(t, DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:post_commit_panic", func(tx *gorm.DB) {
			panic("simulated lost commit acknowledgement")
		}))
		FlushBatchUpdate()
		require.NoError(t, DB.Callback().Update().Remove("test:post_commit_panic"))

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		require.Equal(t, 2000, stored.Quota)

		FlushBatchUpdate()
		stored, err = GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	})

	t.Run("late_refund_after_shutdown_writes_directly_to_db", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 303, Username: "late-refund-303", Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		require.NoError(t, ShutdownBatchUpdaterWithErr())
		require.NoError(t, IncreaseUserQuota(u.Id, 8000, false))

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 10000, stored.Quota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	})

	t.Run("shutdown_db_outage_persists_journal_and_recovers_idempotently", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true
		journalFile := filepath.Join(t.TempDir(), "batch_journal.json")
		t.Setenv("BATCH_UPDATE_JOURNAL_PATH", journalFile)

		u := User{Id: 304, Username: "shutdown-outage-304", Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		attempts := 0
		require.NoError(t, DB.Callback().Update().Before("gorm:begin_transaction").Register("test:db_offline", func(tx *gorm.DB) {
			attempts++
			tx.AddError(fmt.Errorf("db offline"))
		}))
		shutdownErr := ShutdownBatchUpdaterWithErr()
		require.NoError(t, DB.Callback().Update().Remove("test:db_offline"))

		require.Error(t, shutdownErr)
		assert.Equal(t, 5, attempts)
		assert.True(t, GetBatchUpdateHealth().JournalPersisted)
		_, statErr := os.Stat(journalFile)
		require.NoError(t, statErr)

		// Simulate process restart clearing in-memory queues while keeping the persisted disk journal.
		batchItemsMu.Lock()
		batchInFlightItems = nil
		batchItemsMu.Unlock()
		batchUpdaterShutDown.Store(false)

		require.NoError(t, RecoverBatchUpdateJournal())
		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
		_, statAfter := os.Stat(journalFile)
		assert.True(t, errors.Is(statAfter, os.ErrNotExist))
	})
}

type staleRedisRecoveryHook struct {
	evalCalls int
}

func (h *staleRedisRecoveryHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	return ctx, redis.Nil
}

func (h *staleRedisRecoveryHook) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	if cmd.Name() != "evalsha" {
		return nil
	}
	h.evalCalls++
	if h.evalCalls == 1 {
		return fmt.Errorf("redis unavailable before sending")
	}
	cmd.(*redis.Cmd).SetVal([]interface{}{int64(1), int64(2000)})
	cmd.SetErr(nil)
	return nil
}

func (h *staleRedisRecoveryHook) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	return ctx, redis.Nil
}

func (h *staleRedisRecoveryHook) AfterProcessPipeline(ctx context.Context, cmds []redis.Cmder) error {
	return nil
}

func TestRedisOutageRecoveryWithBatchQueueRejectsStaleBalance(t *testing.T) {
	setupUserUpdateTestState(t)
	common.BatchUpdateEnabled = true

	u := User{Id: 305, Username: "redis-dirty-batch-305", Quota: 10000}
	require.NoError(t, DB.Create(&u).Error)

	oldRDB := common.RDB
	client := redis.NewClient(&redis.Options{})
	client.AddHook(&staleRedisRecoveryHook{})
	common.RDB = client
	common.RedisEnabled = true
	t.Cleanup(func() {
		common.RedisEnabled = false
		common.RDB = oldRDB
		_ = client.Close()
	})

	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)

	_, err = PreConsumeUserQuota(u.Id, 8000)
	assert.ErrorIs(t, err, ErrInsufficientUserQuota)

	FlushBatchUpdate()
	stored, err := GetUserById(u.Id, true)
	require.NoError(t, err)
	assert.Equal(t, 2000, stored.Quota)
}

func TestRound3LedgerRacesJournalSafetyAndPublicHealth(t *testing.T) {
	t.Run("refund_committed_before_in_flight_removal_is_not_double_counted", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 311, Username: "refund-commit-311", Quota: 2000}
		require.NoError(t, DB.Create(&u).Error)
		require.NoError(t, IncreaseUserQuota(u.Id, 8000, false))

		var seen int
		var readErr, spendErr error
		ran := false
		require.NoError(t, DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:refund_window", func(tx *gorm.DB) {
			if ran {
				return
			}
			ran = true
			seen, readErr = GetUserQuota(u.Id, true)
			_, spendErr = PreConsumeUserQuota(u.Id, 15000)
		}))
		FlushBatchUpdate()
		require.NoError(t, DB.Callback().Update().Remove("test:refund_window"))

		require.True(t, ran)
		require.NoError(t, readErr)
		assert.Equal(t, 10000, seen)
		assert.ErrorIs(t, spendErr, ErrInsufficientUserQuota)
	})

	t.Run("shutdown_admission_fence_falls_back_to_direct_db_deduct", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 312, Username: "admission-fence-312", Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		ran := false
		var shutdownErr error
		require.NoError(t, DB.Callback().Query().After("gorm:after_query").Register("test:mid_read_shutdown", func(tx *gorm.DB) {
			if ran {
				return
			}
			ran = true
			shutdownErr = ShutdownBatchUpdaterWithErr()
		}))
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, DB.Callback().Query().Remove("test:mid_read_shutdown"))

		require.True(t, ran)
		require.NoError(t, shutdownErr)
		require.NoError(t, err)

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	})

	t.Run("failed_initial_journal_replay_removes_journal_on_subsequent_retry", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 313, Username: "journal-retry-313", Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)
		require.NoError(t, SaveBatchUpdateJournal())

		journalPath := getBatchJournalPath()
		rawJournal, err := os.ReadFile(journalPath)
		require.NoError(t, err)

		ResetBatchUpdaterForTest()
		require.NoError(t, os.WriteFile(journalPath, rawJournal, 0600))

		require.NoError(t, DB.Callback().Update().Before("gorm:begin_transaction").Register("test:replay_offline", func(tx *gorm.DB) {
			tx.AddError(fmt.Errorf("db offline during initial replay"))
		}))
		replayErr := RecoverBatchUpdateJournal()
		require.NoError(t, DB.Callback().Update().Remove("test:replay_offline"))
		require.Error(t, replayErr)
		require.Equal(t, 1, GetBatchUpdateHealth().PendingRecords)
		assert.True(t, GetPublicBatchUpdateHealth().HasError)
		assert.Empty(t, GetPublicBatchUpdateHealth().LastError)

		FlushBatchUpdate()
		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
		_, statErr := os.Stat(journalPath)
		assert.True(t, errors.Is(statErr, os.ErrNotExist))
	})

	t.Run("unreadable_corrupt_journal_is_preserved_across_shutdown", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		journalPath := getBatchJournalPath()
		corrupt := []byte(`[{"batch_id":"broken","kind":"user","target_id":314,"quota_delta":-8000`)
		require.NoError(t, os.WriteFile(journalPath, corrupt, 0600))

		require.Error(t, RecoverBatchUpdateJournal())
		require.Error(t, ShutdownBatchUpdaterWithErr())

		preserved, err := os.ReadFile(journalPath)
		require.NoError(t, err)
		assert.Equal(t, corrupt, preserved)
	})

	t.Run("test_setup_isolates_external_journal_path", func(t *testing.T) {
		externalPath := filepath.Join(t.TempDir(), "external-production-journal.json")
		t.Setenv("BATCH_UPDATE_JOURNAL_PATH", externalPath)
		payload := []byte(`[{"batch_id":"prod-1","kind":"user","target_id":1,"quota_delta":-100}]`)
		require.NoError(t, os.WriteFile(externalPath, payload, 0600))

		setupUserUpdateTestState(t)

		after, err := os.ReadFile(externalPath)
		require.NoError(t, err)
		assert.Equal(t, payload, after)
	})

	t.Run("token_and_user_cache_miss_preserve_identity_and_consistent_quota", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 315, Username: "cache-refill-315", Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		tok := Token{
			Id:                 315,
			UserId:             u.Id,
			Key:                "cacherefilltoken000000000000000000000315",
			Name:               "full-meta-token",
			Status:             common.TokenStatusEnabled,
			ExpiredTime:        -1,
			RemainQuota:        10000,
			Group:              "vip",
			ModelLimitsEnabled: true,
			ModelLimits:        "gpt-4o",
		}
		require.NoError(t, DB.Create(&tok).Error)

		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		oldRDB := common.RDB
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		common.RDB = client
		common.RedisEnabled = true
		t.Cleanup(func() {
			common.RedisEnabled = false
			common.RDB = oldRDB
			_ = client.Close()
		})

		_, err = PreConsumeTokenRemainQuota(tok.Id, tok.Key, 4000, false)
		require.NoError(t, err)
		tokenKey := "token:" + common.GenerateHMAC(tok.Key)
		assert.Equal(t, "315", server.HGet(tokenKey, "UserId"))
		assert.Equal(t, "-1", server.HGet(tokenKey, "ExpiredTime"))
		assert.Equal(t, "vip", server.HGet(tokenKey, "Group"))
		assert.Equal(t, "true", server.HGet(tokenKey, "ModelLimitsEnabled"))

		flushed := false
		require.NoError(t, DB.Callback().Query().After("gorm:after_query").Register("test:flush_on_user_refill", func(tx *gorm.DB) {
			if !flushed {
				flushed = true
				FlushBatchUpdate()
			}
		}))
		remaining, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, DB.Callback().Query().Remove("test:flush_on_user_refill"))
		require.True(t, flushed)
		require.ErrorIs(t, err, ErrInsufficientUserQuota)
		assert.Equal(t, 2000, remaining)
		// The flush revokes an outstanding fill. A subsequent cold read must
		// acquire its own ticket and publish the settled balance.
		remaining, err = PreConsumeUserQuota(u.Id, 8000)
		require.ErrorIs(t, err, ErrInsufficientUserQuota)
		assert.Equal(t, 2000, remaining)
		assert.Equal(t, "2000", server.HGet(getUserCacheKey(u.Id), "Quota"))
	})

	t.Run("mid_transaction_panic_rolls_back_and_releases_db_connection", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		oldDB := DB
		memDB, err := gorm.Open(sqlite.Open("file:txpanic316?mode=memory&cache=shared"), &gorm.Config{})
		require.NoError(t, err)
		pool, err := memDB.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(2)
		DB = memDB
		t.Cleanup(func() {
			DB = oldDB
			_ = pool.Close()
		})
		require.NoError(t, memDB.AutoMigrate(&User{}, &BatchUpdateRecord{}))

		u := User{Id: 316, Username: "tx-panic-316", Quota: 10000}
		require.NoError(t, memDB.Create(&u).Error)
		_, err = PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		ensureBatchIdempotencyReady(memDB)
		require.NoError(t, memDB.Callback().Update().After("gorm:begin_transaction").Before("newapi:batch_idempotency").Register("test:tx_panic", func(tx *gorm.DB) {
			panic("panic inside active transaction")
		}))
		FlushBatchUpdate()
		require.NoError(t, memDB.Callback().Update().Remove("test:tx_panic"))
		assert.Zero(t, pool.Stats().InUse)

		FlushBatchUpdate()
		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
	})
}

func TestRound4ReceiptFailureSidecarJournalAndDeletedTargets(t *testing.T) {
	t.Run("receipt_query_failure_fails_closed_while_refund_is_in_flight", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 321, Username: "receipt-fail-321", Status: common.UserStatusEnabled, Quota: 2000}
		require.NoError(t, DB.Create(&u).Error)
		require.NoError(t, IncreaseUserQuota(u.Id, 8000, false))

		inGap, done := false, false
		var spendErr error
		require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:receipt_err", func(tx *gorm.DB) {
			if inGap && tx.Statement.Table == "batch_update_records" {
				tx.AddError(errors.New("temporary receipt read failure"))
			}
		}))
		require.NoError(t, DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:receipt_gap", func(tx *gorm.DB) {
			if done {
				return
			}
			done = true
			inGap = true
			_, spendErr = PreConsumeUserQuota(u.Id, 15000)
			inGap = false
		}))
		FlushBatchUpdate()
		require.NoError(t, DB.Callback().Update().Remove("test:receipt_gap"))
		require.NoError(t, DB.Callback().Query().Remove("test:receipt_err"))

		require.True(t, done)
		assert.Error(t, spendErr)

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 10000, stored.Quota)
	})

	t.Run("pending_sidecar_journal_is_replayed_and_cleaned_after_quarantine", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 322, Username: "sidecar-322", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		primaryPath := getBatchJournalPath()
		require.NoError(t, os.WriteFile(primaryPath, []byte("["), 0600))
		require.Error(t, RecoverBatchUpdateJournal())

		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		require.NoError(t, DB.Callback().Update().Before("gorm:begin_transaction").Register("test:sidecar_offline", func(tx *gorm.DB) {
			tx.AddError(errors.New("db offline"))
		}))
		shutdownErr := ShutdownBatchUpdaterWithErr()
		require.NoError(t, DB.Callback().Update().Remove("test:sidecar_offline"))
		require.Error(t, shutdownErr)
		require.FileExists(t, primaryPath+".pending")

		require.NoError(t, os.Rename(primaryPath, primaryPath+".quarantined"))
		ResetBatchUpdaterForTest()
		require.NoError(t, RecoverBatchUpdateJournal())

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
		_, statErr := os.Stat(primaryPath + ".pending")
		assert.ErrorIs(t, statErr, os.ErrNotExist)
	})

	t.Run("unknown_journal_entry_kind_is_rejected_and_preserved", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 323, Username: "unknown-kind-323", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		primaryPath := getBatchJournalPath()
		raw := []byte(`[{"batch_id":"unknown-1","kind":"unknown","target_id":323,"quota_delta":-8000}]`)
		require.NoError(t, os.WriteFile(primaryPath, raw, 0600))

		require.Error(t, RecoverBatchUpdateJournal())
		require.FileExists(t, primaryPath)

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 10000, stored.Quota)
	})

	t.Run("soft_deleted_user_posts_and_physical_deletion_has_a_receipt", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 324, Username: "soft-del-324", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)
		require.NoError(t, DeleteUserById(u.Id))

		FlushBatchUpdate()
		var stored User
		require.NoError(t, DB.Unscoped().First(&stored, u.Id).Error)
		assert.Equal(t, 2000, stored.Quota)
		assert.Zero(t, GetBatchUpdateHealth().PendingRecords)

		// Only a verified physical deletion may retire an item without updating the account.
		addNewRecord(BatchUpdateTypeUserQuota, 999999, -500)
		FlushBatchUpdate()
		health := GetBatchUpdateHealth()
		assert.Zero(t, health.PendingRecords)
		var receipt BatchUpdateRecord
		require.NoError(t, DB.Where("skipped_target = ?", "user:999999").First(&receipt).Error)
		assert.Equal(t, "user:999999:-500:0:0", receipt.Payload)
	})
}

func TestRound5JournalConflictBothCorruptAndRestartCacheDirty(t *testing.T) {
	t.Run("conflicting_duplicate_batch_id_across_journals_preserves_both_files", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 331, Username: "dup-conflict-331", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		p := getBatchJournalPath()
		d1, err := common.Marshal([]batchFlushItem{{BatchId: "dup-batch-331", Kind: batchItemKindUser, TargetId: u.Id, QuotaDelta: -1000}})
		require.NoError(t, err)
		d2, err := common.Marshal([]batchFlushItem{{BatchId: "dup-batch-331", Kind: batchItemKindUser, TargetId: u.Id, QuotaDelta: -8000}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, d1, 0600))
		require.NoError(t, os.WriteFile(p+".pending", d2, 0600))

		require.Error(t, RecoverBatchUpdateJournal())
		require.FileExists(t, p)
		require.FileExists(t, p+".pending")

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 10000, stored.Quota)
	})

	t.Run("both_primary_and_sidecar_corrupt_preserves_both_and_writes_numbered_overflow", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 332, Username: "both-corrupt-332", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		p := getBatchJournalPath()
		corruptA := []byte("[{")
		corruptB := []byte(`[{"batch_id":"partial"`)
		require.NoError(t, os.WriteFile(p, corruptA, 0600))
		require.NoError(t, os.WriteFile(p+".pending", corruptB, 0600))
		require.Error(t, RecoverBatchUpdateJournal())

		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)

		require.NoError(t, DB.Callback().Update().Before("gorm:begin_transaction").Register("test:both_corrupt_offline", func(tx *gorm.DB) {
			tx.AddError(errors.New("db offline"))
		}))
		stopErr := ShutdownBatchUpdaterWithErr()
		require.NoError(t, DB.Callback().Update().Remove("test:both_corrupt_offline"))
		require.Error(t, stopErr)

		gotA, err := os.ReadFile(p)
		require.NoError(t, err)
		gotB, err := os.ReadFile(p + ".pending")
		require.NoError(t, err)
		assert.Equal(t, corruptA, gotA)
		assert.Equal(t, corruptB, gotB)
		require.FileExists(t, p+".pending.1")
	})

	t.Run("restart_journal_replay_marks_redis_dirty_until_del_succeeds", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 333, Username: "restart-redis-333", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)
		require.NoError(t, SaveBatchUpdateJournal())
		journalBytes, err := os.ReadFile(getBatchJournalPath())
		require.NoError(t, err)

		ResetBatchUpdaterForTest()
		require.NoError(t, os.WriteFile(getBatchJournalPath(), journalBytes, 0600))

		oldRDB := common.RDB
		client := redis.NewClient(&redis.Options{})
		client.AddHook(&staleRedisRecoveryHook{})
		common.RDB = client
		common.RedisEnabled = true
		t.Cleanup(func() {
			common.RedisEnabled = false
			common.RDB = oldRDB
			_ = client.Close()
		})

		require.NoError(t, RecoverBatchUpdateJournal())
		_, secondErr := PreConsumeUserQuota(u.Id, 8000)
		assert.ErrorIs(t, secondErr, ErrInsufficientUserQuota)

		FlushBatchUpdate()
		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
	})
}

type failingRedisOutageHook struct {
	fail atomic.Bool
	hook *staleRedisRecoveryHook
}

func (h *failingRedisOutageHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if h.fail.Load() {
		cmd.SetErr(errors.New("ERR simulated cache outage"))
		return ctx, errors.New("ERR simulated cache outage")
	}
	return h.hook.BeforeProcess(ctx, cmd)
}

func (h *failingRedisOutageHook) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	return nil
}

func (h *failingRedisOutageHook) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	if h.fail.Load() {
		for _, c := range cmds {
			c.SetErr(errors.New("ERR simulated cache outage"))
		}
		return ctx, errors.New("ERR simulated cache outage")
	}
	return h.hook.BeforeProcessPipeline(ctx, cmds)
}

func (h *failingRedisOutageHook) AfterProcessPipeline(ctx context.Context, cmds []redis.Cmder) error {
	return nil
}

func TestRound6DirtyCacheCleanRestartAndIndependentJournalPreservation(t *testing.T) {
	t.Run("clean_shutdown_during_redis_outage_persists_dirty_cache_across_restart", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 341, Username: "clean-restart-341", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		outageHook := &failingRedisOutageHook{hook: &staleRedisRecoveryHook{}}
		oldRDB := common.RDB
		client := redis.NewClient(&redis.Options{})
		client.AddHook(outageHook)
		common.RDB = client
		common.RedisEnabled = true
		t.Cleanup(func() {
			common.RedisEnabled = false
			common.RDB = oldRDB
			_ = client.Close()
		})

		outageHook.fail.Store(true)
		held, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)
		require.Equal(t, 2000, held)

		// DB flushes cleanly on shutdown while Redis is still down: no batch journal, but dirty cache journal persists.
		require.NoError(t, ShutdownBatchUpdaterWithErr())
		require.NoFileExists(t, getBatchJournalPath())
		require.FileExists(t, getRedisDirtyJournalPath())

		ResetBatchUpdaterForTest()
		outageHook.fail.Store(false)
		require.NoError(t, RecoverBatchUpdateJournal())

		_, secondErr := PreConsumeUserQuota(u.Id, 8000)
		assert.ErrorIs(t, secondErr, ErrInsufficientUserQuota)
		FlushBatchUpdate()
		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 2000, stored.Quota)
	})

	t.Run("conflicting_journals_do_not_drop_independent_sidecar_deduction", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 342, Username: "indep-journal-342", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)

		p := getBatchJournalPath()
		for _, entry := range []struct {
			suffix string
			id     string
			delta  int
		}{
			{"", "shared-342", -500},
			{".pending", "shared-342", -1500},
			{".pending.1", "independent-342", -2000},
		} {
			raw, err := common.Marshal([]batchFlushItem{{BatchId: entry.id, Kind: batchItemKindUser, TargetId: u.Id, QuotaDelta: entry.delta}})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(p+entry.suffix, raw, 0600))
		}

		require.Error(t, RecoverBatchUpdateJournal())
		require.Error(t, ShutdownBatchUpdaterWithErr())
		require.FileExists(t, p)
		require.FileExists(t, p+".pending")

		stored, err := GetUserById(u.Id, true)
		require.NoError(t, err)
		assert.Equal(t, 8000, stored.Quota)
	})
}

func TestRound7DeletedDirectRefundReceiptDigestTokenUpdateAndDirtyIO(t *testing.T) {
	t.Run("direct_refund_settles_soft_deleted_user_and_token_without_undeleting", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = false

		u := User{Id: 351, Username: "del-direct-351", Status: common.UserStatusEnabled, Quota: 10000}
		tk := Token{Id: 351, UserId: u.Id, Key: "round7deletedtoken000000000000000000351", Name: "r7del", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		require.NoError(t, DB.Create(&tk).Error)

		_, err := PreConsumeUserQuota(u.Id, 4000)
		require.NoError(t, err)
		_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 4000, false)
		require.NoError(t, err)

		require.NoError(t, DB.Delete(&tk).Error)
		require.NoError(t, DB.Delete(&u).Error)

		require.NoError(t, IncreaseUserQuota(u.Id, 4000, false))
		require.NoError(t, IncreaseTokenQuota(tk.Id, tk.Key, 4000))

		var afterU User
		var afterTk Token
		require.NoError(t, DB.Unscoped().First(&afterU, u.Id).Error)
		require.NoError(t, DB.Unscoped().First(&afterTk, tk.Id).Error)
		assert.Equal(t, 10000, afterU.Quota)
		assert.True(t, afterU.DeletedAt.Valid)
		assert.Equal(t, 10000, afterTk.RemainQuota)
		assert.Zero(t, afterTk.UsedQuota)
		assert.True(t, afterTk.DeletedAt.Valid)

		// Non-existent IDs must return an error rather than reporting false success.
		assert.Error(t, IncreaseUserQuota(999351, 100, false))
		assert.Error(t, IncreaseTokenQuota(999351, "missing", 100))
	})

	t.Run("persisted_receipt_digest_rejects_later_conflicting_payload_and_preserves_journal", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 352, Username: "receipt-digest-352", Status: common.UserStatusEnabled, Quota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		p := getBatchJournalPath()

		writeAndRecover := func(delta int) error {
			raw, err := common.Marshal([]batchFlushItem{{BatchId: "receipt-352", Kind: batchItemKindUser, TargetId: u.Id, QuotaDelta: delta}})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(p, raw, 0600))
			ResetBatchUpdaterForTest()
			return RecoverBatchUpdateJournal()
		}

		require.NoError(t, writeAndRecover(-500))
		require.NoFileExists(t, p)
		require.NoError(t, writeAndRecover(-500))
		require.NoFileExists(t, p)

		err := writeAndRecover(-1500)
		require.Error(t, err)
		require.FileExists(t, p)

		stored, dbErr := GetUserById(u.Id, true)
		require.NoError(t, dbErr)
		assert.Equal(t, 9500, stored.Quota)
	})

	t.Run("token_get_by_id_during_flush_and_status_toggle_preserve_batched_deduction", func(t *testing.T) {
		setupUserUpdateTestState(t)
		common.BatchUpdateEnabled = true

		u := User{Id: 353, Username: "tok-refill-353", Status: common.UserStatusEnabled, Quota: 10000}
		tk := Token{Id: 353, UserId: u.Id, Key: "round7tokrefill000000000000000000000353", Name: "r7tok", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 10000}
		require.NoError(t, DB.Create(&u).Error)
		require.NoError(t, DB.Create(&tk).Error)

		held, err := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
		require.NoError(t, err)
		require.Equal(t, 2000, held)

		clean, err := GetTokenByIds(tk.Id, u.Id)
		require.NoError(t, err)
		assert.Equal(t, 2000, clean.RemainQuota)
		clean.Status = common.TokenStatusDisabled
		require.NoError(t, clean.Update())
		clean.Status = common.TokenStatusEnabled
		require.NoError(t, clean.Update())

		_, secondErr := PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
		assert.ErrorIs(t, secondErr, ErrInsufficientTokenQuota)

		var finalTk Token
		require.NoError(t, DB.First(&finalTk, tk.Id).Error)
		assert.Equal(t, 2000, finalTk.RemainQuota)
		assert.Equal(t, 8000, finalTk.UsedQuota)
	})

	t.Run("dirty_cache_write_failure_and_corrupt_journal_surface_errors_and_prevent_stale_overdraft", func(t *testing.T) {
		for _, mode := range []string{"write_failure", "truncated"} {
			setupUserUpdateTestState(t)
			common.BatchUpdateEnabled = true

			u := User{Id: 354, Username: "dirty-io-354", Status: common.UserStatusEnabled, Quota: 10000}
			require.NoError(t, DB.Create(&u).Error)

			outageHook := &failingRedisOutageHook{hook: &staleRedisRecoveryHook{}}
			oldRDB := common.RDB
			client := redis.NewClient(&redis.Options{})
			client.AddHook(outageHook)
			common.RDB = client
			common.RedisEnabled = true

			dirtyPath := getRedisDirtyJournalPath()
			if mode == "write_failure" {
				require.NoError(t, os.Mkdir(dirtyPath+".tmp", 0700))
			}

			outageHook.fail.Store(true)
			_, err := PreConsumeUserQuota(u.Id, 8000)
			require.NoError(t, err)

			shutErr := ShutdownBatchUpdaterWithErr()
			if mode == "write_failure" {
				assert.Error(t, shutErr)
			} else {
				require.NoError(t, shutErr)
				require.NoError(t, os.WriteFile(dirtyPath, []byte("{"), 0600))
			}

			ResetBatchUpdaterForTest()
			outageHook.fail.Store(false)
			recErr := RecoverBatchUpdateJournal()
			if mode == "truncated" {
				assert.Error(t, recErr)
				require.FileExists(t, dirtyPath)
			}

			_, secondErr := PreConsumeUserQuota(u.Id, 8000)
			assert.ErrorIs(t, secondErr, ErrInsufficientUserQuota)
			FlushBatchUpdate()
			stored, dbErr := GetUserById(u.Id, true)
			require.NoError(t, dbErr)
			assert.Equal(t, 2000, stored.Quota)

			common.RedisEnabled = false
			common.RDB = oldRDB
			_ = client.Close()
		}
	})
}

func setupQuotaCache(t *testing.T) (*miniredis.Miniredis, User, Token) {
	t.Helper()
	setupUserUpdateTestState(t)
	server := miniredis.RunT(t)
	oldRedis, oldFrequency := common.RDB, common.SyncFrequency
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RDB, common.SyncFrequency = client, 60
	common.RedisEnabled, common.BatchUpdateEnabled = true, true
	t.Cleanup(func() {
		common.RDB, common.SyncFrequency = oldRedis, oldFrequency
		require.NoError(t, client.Close())
	})
	user := User{Id: 811, Username: "quota-cache", Status: common.UserStatusEnabled, Quota: 11000}
	token := Token{Id: 812, UserId: user.Id, Key: "quota-cache-key", RemainQuota: 11000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, DB.Create(&user).Error)
	require.NoError(t, DB.Create(&token).Error)
	// The fixture recreates the same token via GORM instead of Token.Insert.
	// Discard the previous test's negative entry just as insertion would.
	clearInvalidTokenNegativeCache(token.Key)
	return server, user, token
}

func TestFirstDebitAfterRestartUsesNewSequence(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	require.NoError(t, DecreaseUserQuota(u.Id, 1000, false))
	require.NoError(t, DecreaseTokenQuota(tk.Id, tk.Key, 1000))
	_, err := PreConsumeUserQuota(u.Id, 1000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 1000, false)
	require.NoError(t, err)
	require.NoError(t, ShutdownBatchUpdaterWithErr())
	ResetBatchUpdaterForTest()
	require.NoError(t, RecoverBatchUpdateJournal())

	require.NoError(t, DecreaseUserQuota(u.Id, 7000, false))
	require.NoError(t, DecreaseTokenQuota(tk.Id, tk.Key, 7000))
	_, err = PreConsumeUserQuota(u.Id, 8000)
	assert.ErrorIs(t, err, ErrInsufficientUserQuota)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	assert.ErrorIs(t, err, ErrInsufficientTokenQuota)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&u, u.Id).Error)
	require.NoError(t, DB.First(&tk, tk.Id).Error)
	assert.Equal(t, 2000, u.Quota)
	assert.Equal(t, 2000, tk.RemainQuota)
	assert.Equal(t, 9000, tk.UsedQuota)
}

// Interleave the second request after the server deducted the first hold,
// before the first caller has received the result and queued its SQL update.
type quotaAfterDebitHook struct {
	afterDebit func()
}

func (*quotaAfterDebitHook) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (h *quotaAfterDebitHook) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	if h.afterDebit != nil && cmd.Err() == nil && (cmd.Name() == "evalsha" || cmd.Name() == "eval") {
		run := h.afterDebit
		h.afterDebit = nil
		run()
	}
	return nil
}
func (*quotaAfterDebitHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*quotaAfterDebitHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestQuotaExpiryDuringHold(t *testing.T) {
	for _, scope := range []string{"wallet", "token"} {
		t.Run(scope, func(t *testing.T) {
			server, u, tk := setupQuotaCache(t)
			reserve := func(amount int) (int, error) {
				if scope == "token" {
					return PreConsumeTokenRemainQuota(tk.Id, tk.Key, amount, false)
				}
				return PreConsumeUserQuota(u.Id, amount)
			}
			_, err := reserve(1000)
			require.NoError(t, err)
			FlushBatchUpdate()
			var secondErr error
			common.RDB.AddHook(&quotaAfterDebitHook{afterDebit: func() {
				server.FastForward(time.Hour)
				_, secondErr = reserve(8000)
			}})
			_, err = reserve(8000)
			require.NoError(t, err)
			FlushBatchUpdate()
			if scope == "token" {
				assert.ErrorIs(t, secondErr, ErrInsufficientTokenQuota)
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Equal(t, 2000, tk.RemainQuota)
			} else {
				assert.ErrorIs(t, secondErr, ErrInsufficientUserQuota)
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Equal(t, 2000, u.Quota)
			}
		})
	}
}

func TestCorruptInvalidationJournalPreservesUnrelatedRedisRecords(t *testing.T) {
	server, u, tk := setupQuotaCache(t)
	require.NoError(t, populateUserBaseCache(u.ToBaseUser()))
	require.NoError(t, cacheSetTokenPreserveQuota(tk))
	require.NoError(t, server.Set("user:preferences:42", "saved"))
	server.HSet("token:sync:state", "cursor", "42")
	path := getRedisDirtyJournalPath()
	require.NoError(t, os.WriteFile(path, []byte("{"), 0600))
	require.Error(t, RecoverBatchUpdateJournal())
	assert.FileExists(t, path)
	assert.False(t, server.Exists(getUserCacheKey(u.Id)))
	assert.False(t, server.Exists("token:"+common.GenerateHMAC(tk.Key)))
	value, err := server.Get("user:preferences:42")
	require.NoError(t, err)
	assert.Equal(t, "saved", value)
	assert.Equal(t, "42", server.HGet("token:sync:state", "cursor"))
}

func TestCacheMirrorReadFailureRejectsStaleBalance(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	require.NoError(t, populateUserBaseCache(u.ToBaseUser()))
	require.NoError(t, DB.Model(&u).Update("quota", 2000).Error)
	ensureBatchIdempotencyReady(DB)
	require.NoError(t, DB.Create(&BatchDirtyCacheRecord{Kind: batchItemKindUser, TargetId: u.Id}).Error)
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:mirror_unavailable", func(tx *gorm.DB) {
		if tx.Statement.Table == "batch_dirty_cache_records" {
			tx.AddError(errors.New("invalidation records unavailable"))
		}
	}))
	recoverErr := RecoverBatchUpdateJournal()
	require.NoError(t, DB.Callback().Query().Remove("test:mirror_unavailable"))
	require.Error(t, recoverErr)
	assert.True(t, GetPublicBatchUpdateHealth().HasError)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	assert.ErrorIs(t, err, ErrInsufficientUserQuota)
	require.NoError(t, RecoverBatchUpdateJournal())
	_, err = PreConsumeUserQuota(u.Id, 2000)
	require.NoError(t, err)
	FlushBatchUpdate()
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Zero(t, u.Quota)
}

func TestRecoveryKeepsJournalWithUnverifiableReceipt(t *testing.T) {
	setupUserUpdateTestState(t)
	common.BatchUpdateEnabled = true
	u := User{Id: 817, Username: "old-receipt", Quota: 9500}
	require.NoError(t, DB.Create(&u).Error)
	ensureBatchIdempotencyReady(DB)
	require.NoError(t, DB.Create(&BatchUpdateRecord{BatchId: "legacy", CreatedAt: common.GetTimestamp()}).Error)
	items := []batchFlushItem{{BatchId: "legacy", Kind: batchItemKindUser, TargetId: u.Id, QuotaDelta: -1500}}
	data, err := common.Marshal(items)
	require.NoError(t, err)
	path := getBatchJournalPath()
	require.NoError(t, os.WriteFile(path, data, 0600))
	require.Error(t, RecoverBatchUpdateJournal())
	require.Error(t, ShutdownBatchUpdaterWithErr())
	stored, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, data, stored)
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 9500, u.Quota)
}

func TestTokenQuotaEditRejectsConcurrentDebit(t *testing.T) {
	setupUserUpdateTestState(t)
	tk := Token{Id: 818, UserId: 1, Key: "edit-under-load", Name: "original", RemainQuota: 10000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, DB.Create(&tk).Error)
	stale, err := GetTokenByIds(tk.Id, tk.UserId)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	newQuota := 5000
	require.ErrorIs(t, stale.UpdateWithQuota(&newQuota), ErrTokenQuotaChanged)
	stale.Name = "renamed"
	require.NoError(t, stale.Update())
	require.NoError(t, DB.First(&tk, tk.Id).Error)
	assert.Equal(t, "renamed", tk.Name)
	assert.Equal(t, 2000, tk.RemainQuota)
	assert.Equal(t, 8000, tk.UsedQuota)
}

func TestDirectQuotaPanicDoesNotBlockNextBalanceRead(t *testing.T) {
	setupUserUpdateTestState(t)
	u := User{Id: 819, Username: "interrupted-update", Quota: 5000}
	tk := Token{Id: 820, UserId: u.Id, Key: "interrupted-token", RemainQuota: 5000}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Create(&tk).Error)
	require.NoError(t, DB.Callback().Update().Before("gorm:begin_transaction").Register("test:interrupt_quota", func(*gorm.DB) {
		panic("update interrupted")
	}))
	assert.Panics(t, func() { _ = IncreaseUserQuota(u.Id, 1500, true) })
	assert.Panics(t, func() { _ = IncreaseTokenQuota(tk.Id, tk.Key, 1500) })
	require.NoError(t, DB.Callback().Update().Remove("test:interrupt_quota"))
	wallet, err := GetUserCache(u.Id)
	require.NoError(t, err)
	token, err := GetTokenByIds(tk.Id, u.Id)
	require.NoError(t, err)
	assert.Equal(t, 5000, wallet.Quota)
	assert.Equal(t, 5000, token.RemainQuota)
}
