package service

import (
	"bytes"
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"testing"
	"time"
)

type sunoFailurePollingAdaptor struct {
	failReason string
	status     string
}

func (a *sunoFailurePollingAdaptor) Init(_ *relaycommon.RelayInfo) {}

func (a *sunoFailurePollingAdaptor) FetchTask(_ string, _ string, body map[string]any, _ string) (*http.Response, error) {
	taskIDs, _ := body["ids"].([]string)
	items := make([]dto.SunoDataResponse, 0, len(taskIDs))
	status := a.status
	if status == "" {
		status = string(model.TaskStatusFailure)
	}
	for _, taskID := range taskIDs {
		items = append(items, dto.SunoDataResponse{
			TaskID:     taskID,
			Status:     status,
			FailReason: a.failReason,
			FinishTime: time.Now().Unix(),
		})
	}

	responseBody, err := common.Marshal(dto.TaskResponse[[]dto.SunoDataResponse]{
		Code: dto.TaskSuccessCode,
		Data: items,
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(responseBody)),
	}, nil
}

func (a *sunoFailurePollingAdaptor) ParseTaskResult([]byte) (*relaycommon.TaskInfo, error) {
	return nil, nil
}

func (a *sunoFailurePollingAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return 0
}

func TestUpdateSunoTasksStalePollsRefundExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name                                                     string
		subscription, writeFailure, alreadyCompleted, reasonOnly bool
	}{
		{name: "wallet"},
		{name: "subscription", subscription: true},
		{name: "database failure then retry", writeFailure: true},
		{name: "already completed", alreadyCompleted: true},
		{name: "failure reason without failure status", reasonOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)

			const userID, tokenID, channelID = 401, 401, 401
			const initialUserQuota, initialTokenQuota, taskQuota = 10_000, 6_000, 2_500
			const publicTaskID, upstreamTaskID = "suno_public_refund_once", "suno_upstream_refund_once"

			seedUser(t, userID, initialUserQuota)
			seedToken(t, tokenID, userID, "sk-suno-refund-once", initialTokenQuota)
			baseURL := "https://suno.invalid"
			require.NoError(t, model.DB.Create(&model.Channel{
				Id:      channelID,
				Type:    constant.ChannelTypeSunoAPI,
				Name:    "suno_refund_once",
				Key:     "sk-suno-channel",
				Status:  common.ChannelStatusEnabled,
				BaseURL: &baseURL,
			}).Error)

			task := makeTask(userID, channelID, taskQuota, tokenID, BillingSourceWallet, 0)
			if tc.subscription {
				seedSubscription(t, 401, userID, 20000, 5000)
				task.PrivateData.BillingSource = BillingSourceSubscription
				task.PrivateData.SubscriptionId = 401
			}
			task.TaskID = publicTaskID
			task.Platform = constant.TaskPlatformSuno
			task.Status = model.TaskStatusInProgress
			task.Progress = "50%"
			task.SubmitTime = time.Now().Unix()
			task.PrivateData.UpstreamTaskID = upstreamTaskID
			require.NoError(t, model.DB.Create(task).Error)

			var firstPollTask model.Task
			var staleSecondPollTask model.Task
			require.NoError(t, model.DB.First(&firstPollTask, task.ID).Error)
			require.NoError(t, model.DB.First(&staleSecondPollTask, task.ID).Error)

			adaptor := &sunoFailurePollingAdaptor{failReason: "upstream failed"}
			if tc.reasonOnly {
				adaptor.status = string(model.TaskStatusInProgress)
			}
			previousFactory := GetTaskAdaptorFunc
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
			t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })
			if tc.alreadyCompleted {
				require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("status", model.TaskStatusSuccess).Error)
			}
			if tc.writeFailure {
				require.NoError(t, model.DB.Exec(`CREATE TRIGGER reject_suno_update BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT, 'test write failure'); END`).Error)
				require.NoError(t, updateSunoTasks(context.Background(), channelID, []string{upstreamTaskID}, map[string]*model.Task{upstreamTaskID: &firstPollTask}))
				require.NoError(t, model.DB.Exec("DROP TRIGGER reject_suno_update").Error)
				assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
				assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
				assert.Zero(t, countLogs(t))
				require.NoError(t, model.DB.First(&firstPollTask, task.ID).Error)
				assert.EqualValues(t, model.TaskStatusInProgress, firstPollTask.Status)
			}

			require.NoError(t, updateSunoTasks(context.Background(), channelID, []string{upstreamTaskID}, map[string]*model.Task{
				upstreamTaskID: &firstPollTask,
			}))
			require.NoError(t, updateSunoTasks(context.Background(), channelID, []string{upstreamTaskID}, map[string]*model.Task{
				upstreamTaskID: &staleSecondPollTask,
			}))

			var reloaded model.Task
			require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
			if tc.alreadyCompleted {
				assert.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
				assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
				assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
				assert.Zero(t, countLogs(t))
				return
			}
			assert.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
			if tc.subscription {
				assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
				assert.EqualValues(t, 5000-taskQuota, getSubscriptionUsed(t, 401))
			} else {
				assert.Equal(t, initialUserQuota+taskQuota, getUserQuota(t, userID))
			}
			assert.Equal(t, initialTokenQuota+taskQuota, getTokenRemainQuota(t, tokenID))
			assert.Equal(t, int64(1), countLogs(t))
		})
	}
}
