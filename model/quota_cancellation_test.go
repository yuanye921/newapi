package model

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCancellationSQLiteWALAndStatusRollback(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "subscriptions.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	old := DB
	DB = db
	t.Cleanup(func() { DB = old; require.NoError(t, sqlDB.Close()) })
	var journal string
	require.NoError(t, db.Raw("PRAGMA journal_mode=WAL").Scan(&journal).Error)
	require.Equal(t, "wal", journal)
	require.NoError(t, db.AutoMigrate(&UserSubscription{}, &SubscriptionPreConsumeRecord{}))
	sub := UserSubscription{UserId: 11, AmountTotal: 100000, AmountUsed: 30000}
	require.NoError(t, db.Create(&sub).Error)
	record := SubscriptionPreConsumeRecord{RequestId: "wal-retry", UserId: sub.UserId, UserSubscriptionId: sub.Id, PreConsumed: 10000, Status: "consumed"}
	require.NoError(t, db.Create(&record).Error)
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:refund_status_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "subscription_pre_consume_records" {
			tx.AddError(errors.New("status not saved"))
		}
	}))
	err = RefundSubscriptionPreConsume(record.RequestId)
	require.NoError(t, db.Callback().Update().Remove("test:refund_status_failure"))
	require.Error(t, err)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 30000, sub.AmountUsed)
	sqlDB.SetMaxOpenConns(1)
	for range 3 {
		require.NoError(t, RefundSubscriptionPreConsume(record.RequestId))
		require.NoError(t, db.First(&sub, sub.Id).Error)
		require.NoError(t, db.First(&record, record.Id).Error)
		assert.EqualValues(t, 20000, sub.AmountUsed)
		assert.Equal(t, "refunded", record.Status)
	}
}

func TestCancellationDeletedChannelAndSharedAccount(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	ch := Channel{Id: 973, Name: "deleted", Key: "local"}
	require.NoError(t, DB.Create(&ch).Error)
	UpdateChannelUsedQuota(ch.Id, 500)
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	require.NoError(t, DB.Unscoped().Delete(&ch).Error)
	require.NoError(t, DB.Unscoped().Delete(&u).Error)
	require.NoError(t, DB.Unscoped().Delete(&tk).Error)
	FlushBatchUpdate()
	assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	var count int64
	require.NoError(t, DB.Model(&BatchQuotaHold{}).Count(&count).Error)
	assert.Zero(t, count)
	var targets []string
	require.NoError(t, DB.Model(&BatchUpdateRecord{}).Where("skipped_target <> ?", "").Pluck("skipped_target", &targets).Error)
	assert.ElementsMatch(t, []string{"user:811", "token:812", "channel:973"}, targets)
	require.NoError(t, ShutdownBatchUpdaterWithErr())
	assert.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
}

func TestCancellationDeletedRefundParticipant(t *testing.T) {
	for _, deleted := range []string{"user", "token"} {
		t.Run(deleted, func(t *testing.T) {
			_, u, tk := setupQuotaCache(t)
			common.BatchUpdateEnabled = false
			_, err := PreConsumeUserQuota(u.Id, 8000)
			require.NoError(t, err)
			_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
			require.NoError(t, err)
			credit := NewQuotaRefund(u.Id, 8000, tk.Id, tk.Key, 8000)
			require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:refund_participant_offline", func(tx *gorm.DB) {
				if tx.Statement.Table == "tokens" {
					tx.AddError(errors.New("unavailable"))
				}
			}))
			err = credit.Apply()
			require.NoError(t, DB.Callback().Update().Remove("test:refund_participant_offline"))
			require.Error(t, err)
			if deleted == "user" {
				require.NoError(t, DB.Unscoped().Delete(&u).Error)
			} else {
				require.NoError(t, DB.Unscoped().Delete(&tk).Error)
			}
			ResetBatchUpdaterForTest()
			require.NoError(t, RecoverBatchUpdateJournal())
			require.NoError(t, credit.Apply())
			if deleted == "user" {
				require.NoError(t, DB.First(&tk, tk.Id).Error)
				assert.Equal(t, 11000, tk.RemainQuota)
				assert.Zero(t, tk.UsedQuota)
			} else {
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Equal(t, 11000, u.Quota)
			}
			assert.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
			assert.False(t, HasBlockingBatchRecovery())
		})
	}
}

func TestCancellationDirectStartupRetriesOnlySettlements(t *testing.T) {
	_, u, tk := setupQuotaCache(t)
	common.BatchUpdateEnabled = false
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	_, err = PreConsumeTokenRemainQuota(tk.Id, tk.Key, 8000, false)
	require.NoError(t, err)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:direct_boot", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(errors.New("offline at startup"))
		}
	}))
	err = RefundQuotaHold(u.Id, 8000, tk.Id, tk.Key, 8000)
	RecordSettlementUsage(u.Id, 0, 500, 0, err)
	ResetBatchUpdaterForTest()
	recoverErr := RecoverBatchUpdateJournal()
	require.NoError(t, DB.Callback().Update().Remove("test:direct_boot"))
	require.Error(t, err)
	require.Error(t, recoverErr)
	assert.False(t, HasBlockingBatchRecovery())
	assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	assert.True(t, GetBatchUpdateHealth().JournalPersisted)
	q, err := GetUserQuota(u.Id, true)
	require.NoError(t, err)
	assert.Equal(t, 3000, q)
	for range 2 {
		FlushBatchUpdate()
		require.NoError(t, DB.First(&u, u.Id).Error)
		require.NoError(t, DB.First(&tk, tk.Id).Error)
		assert.Equal(t, 11000, u.Quota)
		assert.Equal(t, 500, u.UsedQuota)
		assert.Equal(t, 1, u.RequestCount)
		assert.Equal(t, 11000, tk.RemainQuota)
		assert.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
	}
}

func TestCancellationDirectStartupStillBlocksUnpostedDebit(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	common.RedisEnabled = false
	_, err := PreConsumeUserQuota(u.Id, 8000)
	require.NoError(t, err)
	ResetBatchUpdaterForTest()
	common.BatchUpdateEnabled = false
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:debit_boot", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(errors.New("debit unavailable"))
		}
	}))
	err = RecoverBatchUpdateJournal()
	require.NoError(t, DB.Callback().Update().Remove("test:debit_boot"))
	require.Error(t, err)
	require.True(t, HasBlockingBatchRecovery())
	FlushBatchUpdate()
	require.False(t, HasBlockingBatchRecovery())
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 3000, u.Quota)
}

func TestCancellationPreApprovalSchemaKeepsLiveHolds(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "legacy.sqlite")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	old := DB
	DB = db
	t.Cleanup(func() { DB = old; require.NoError(t, sqlDB.Close()) })
	type legacyHold struct {
		BatchId   string `gorm:"primaryKey;type:varchar(64)"`
		Kind      string `gorm:"type:varchar(16);not null;default:''"`
		TargetId  int    `gorm:"not null;default:0"`
		Amount    int64  `gorm:"not null"`
		CreatedAt int64  `gorm:"index;not null;default:0"`
	}
	require.NoError(t, db.Table("batch_quota_holds").AutoMigrate(&legacyHold{}))
	require.NoError(t, db.AutoMigrate(&User{}))
	u := User{Id: 419, Username: "legacy-account", Quota: 10000}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Table("users").Where("id = ?", u.Id).UpdateColumn("batch_reserved", 8000).Error)
	legacy := legacyHold{BatchId: "accepted-user-419", Kind: "user", Amount: 8000, TargetId: u.Id, CreatedAt: common.GetTimestamp()}
	require.NoError(t, db.Table("batch_quota_holds").Create(&legacy).Error)
	require.NoError(t, ensureBatchIdempotencyReady(db))
	require.NoError(t, db.AutoMigrate(&BatchQuotaHold{}))
	require.NoError(t, executeBatchFlushItem(batchFlushItem{BatchId: legacy.BatchId, Kind: "user", TargetId: u.Id, QuotaDelta: -8000, SharedQuota: true}))
	require.NoError(t, db.First(&u, u.Id).Error)
	assert.Equal(t, 2000, u.Quota)
	assert.Zero(t, u.BatchReserved)
}

func TestCancellationFailedProofKeepsOnlyUnverifiedFile(t *testing.T) {
	_, u, _ := setupQuotaCache(t)
	common.RedisEnabled = false
	ch := Channel{Id: 974, Name: "deleted", Key: "local"}
	require.NoError(t, DB.Create(&ch).Error)
	UpdateChannelUsedQuota(ch.Id, 500)
	require.NoError(t, DB.Unscoped().Delete(&ch).Error)
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:deletion_unverified", func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" {
			tx.AddError(errors.New("cannot verify missing row"))
		}
	}))
	func() {
		defer DB.Callback().Query().Remove("test:deletion_unverified")
		FlushBatchUpdate()
		require.Equal(t, 1, GetBatchUpdateHealth().PendingRecords)
		files := discoverBatchJournalFiles(getBatchJournalPath())
		require.Len(t, files, 1)
		_, err := PreConsumeUserQuota(u.Id, 8000)
		require.NoError(t, err)
		FlushBatchUpdate()
		assert.Equal(t, files, discoverBatchJournalFiles(getBatchJournalPath()))
		require.NoError(t, DB.First(&u, u.Id).Error)
		assert.Equal(t, 3000, u.Quota)
		var count int64
		require.NoError(t, DB.Model(&BatchUpdateRecord{}).Where("skipped_target = ?", "channel:974").Count(&count).Error)
		assert.Zero(t, count)
	}()
	FlushBatchUpdate()
	assert.Zero(t, GetBatchUpdateHealth().PendingRecords)
	assert.Empty(t, discoverBatchJournalFiles(getBatchJournalPath()))
}
