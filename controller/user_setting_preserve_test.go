package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound20UpdateUserSettingPreservesBillingPreference(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	u := model.User{Username: "notify"}
	u.SetSetting(dto.UserSetting{BillingPreference: "subscription_only", Language: "ja", SidebarModules: "custom", AcceptUnsetRatioModel: true, RecordIpLog: true})
	require.NoError(t, db.Create(&u).Error)
	c, w := newAuthenticatedContext(t, http.MethodPut, "/api/user/setting", map[string]any{"notify_type": dto.NotifyTypeEmail, "quota_warning_threshold": 50, "record_ip_log": false}, u.Id)
	UpdateUserSetting(c)
	require.True(t, decodeAPIResponse(t, w).Success, w.Body.String())
	require.NoError(t, db.First(&u, u.Id).Error)
	setting := u.GetSetting()
	assert.Equal(t, "subscription_only", setting.BillingPreference)
	assert.Equal(t, "ja", setting.Language)
	assert.Equal(t, "custom", setting.SidebarModules)
	assert.True(t, setting.AcceptUnsetRatioModel)
	assert.False(t, setting.RecordIpLog)
	assert.EqualValues(t, 50, setting.QuotaWarningThreshold)
}
