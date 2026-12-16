package service

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRound20TaskSubscriptionSettlement(t *testing.T) {
	truncate(t)
	seedUser(t, 1, 50000)
	seedToken(t, 2, 1, "task-sub", 90000)
	seedChannel(t, 3)
	seedSubscription(t, 4, 1, 15000, 10000)
	task := makeTask(1, 3, 10000, 2, BillingSourceSubscription, 4)
	require.NoError(t, task.Insert())
	RecalculateTaskQuota(t.Context(), task, 30000, "final")
	assert.EqualValues(t, 15000, getSubscriptionUsed(t, 4))
	assert.Equal(t, 85000, getTokenRemainQuota(t, 2))
	assert.Equal(t, 50000, getUserQuota(t, 1))
	var row model.Task
	require.NoError(t, model.DB.First(&row, task.ID).Error)
	assert.Equal(t, 15000, row.Quota)
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, 3).Error)
	assert.EqualValues(t, 20000, channel.UsedQuota)
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, 5000, log.Quota)
	var other struct {
		Admin struct {
			Cap struct {
				Charged     int `json:"charged_quota"`
				Actual      int `json:"actual_quota"`
				Uncollected int `json:"uncollected_quota"`
			} `json:"overdraft_cap"`
		} `json:"admin_info"`
	}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, 15000, other.Admin.Cap.Charged)
	assert.Equal(t, 30000, other.Admin.Cap.Actual)
	assert.Equal(t, 15000, other.Admin.Cap.Uncollected)
}

func TestRound20TaskRefundRecovery(t *testing.T) {
	for _, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
		t.Run(source, func(t *testing.T) {
			truncate(t)
			path := filepath.Join(t.TempDir(), "ledger")
			t.Setenv("BATCH_UPDATE_JOURNAL_PATH", path)
			model.ResetBatchUpdaterForTest()
			t.Cleanup(model.ResetBatchUpdaterForTest)
			seedUser(t, 1, 2000)
			seedToken(t, 2, 1, "task-deleted", 2000)
			seedChannel(t, 3)
			seedSubscription(t, 4, 1, 15000, 8000)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 2).Update("used_quota", 8000).Error)
			require.NoError(t, model.DB.Delete(&model.Token{}, 2).Error)
			task := makeTask(1, 3, 8000, 2, source, 4)
			require.NoError(t, task.Insert())
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("test:task_token_outage", func(tx *gorm.DB) {
				if tx.Statement.Table == "tokens" {
					tx.AddError(sql.ErrConnDone)
				}
			}))
			if source == BillingSourceWallet {
				RefundTaskQuota(t.Context(), task, "failed")
			} else {
				RecalculateTaskQuota(t.Context(), task, 2000, "overpaid")
			}
			require.NoError(t, model.DB.Callback().Update().Remove("test:task_token_outage"))
			assert.Equal(t, 2000, getUserQuota(t, 1))
			assert.EqualValues(t, 8000, getSubscriptionUsed(t, 4))
			pending, err := filepath.Glob(path + ".pending.refund-*")
			require.NoError(t, err)
			require.Len(t, pending, 1)
			model.ResetBatchUpdaterForTest()
			require.NoError(t, model.RecoverBatchUpdateJournal())
			model.FlushBatchUpdate()
			assert.NoFileExists(t, pending[0])
			var token model.Token
			require.NoError(t, model.DB.Unscoped().First(&token, 2).Error)
			assert.True(t, token.DeletedAt.Valid)
			if source == BillingSourceWallet {
				assert.Equal(t, 10000, getUserQuota(t, 1))
				assert.Equal(t, 10000, token.RemainQuota)
				assert.Zero(t, token.UsedQuota)
			} else {
				assert.Equal(t, 2000, getUserQuota(t, 1))
				assert.EqualValues(t, 2000, getSubscriptionUsed(t, 4))
				var recovered model.Task
				require.NoError(t, model.DB.First(&recovered, task.ID).Error)
				assert.Equal(t, 2000, recovered.Quota)
				assert.Equal(t, 8000, token.RemainQuota)
				assert.Equal(t, 2000, token.UsedQuota)
			}
		})
	}
}

func TestRound20WalletTaskDeltaRollsBackTogether(t *testing.T) {
	truncate(t)
	seedUser(t, 1, 5000)
	seedToken(t, 1, 1, "same-shard", 5000)
	seedChannel(t, 1)
	task := makeTask(1, 1, 2000, 1, BillingSourceWallet, 0)
	require.NoError(t, task.Insert())
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("test:task_delta_fail", func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			tx.AddError(sql.ErrConnDone)
		}
	}))
	RecalculateTaskQuota(t.Context(), task, 4000, "final")
	require.NoError(t, model.DB.Callback().Update().Remove("test:task_delta_fail"))
	assert.Equal(t, 5000, getUserQuota(t, 1))
	assert.Equal(t, 5000, getTokenRemainQuota(t, 1))
	assert.Equal(t, 2000, task.Quota)
}
