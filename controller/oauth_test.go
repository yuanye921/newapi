package controller

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type oauthTestProvider struct{}

func (oauthTestProvider) GetName() string { return "GitHub" }

func (oauthTestProvider) IsEnabled() bool { return true }

func (oauthTestProvider) ExchangeToken(context.Context, string, *gin.Context) (*oauth.OAuthToken, error) {
	return nil, errors.New("not used")
}

func (oauthTestProvider) GetUserInfo(context.Context, *oauth.OAuthToken) (*oauth.OAuthUser, error) {
	return nil, errors.New("not used")
}

func (oauthTestProvider) IsUserIDTaken(string) bool { return false }

func (oauthTestProvider) FillUserByProviderID(*model.User, string) error { return gorm.ErrRecordNotFound }

func (oauthTestProvider) SetProviderUserID(user *model.User, providerUserID string) {
	user.GitHubId = providerUserID
}

func (oauthTestProvider) GetProviderPrefix() string { return "github_" }

type oauthTestSession struct {
	values map[any]any
}

func (s *oauthTestSession) ID() string { return "test-session" }

func (s *oauthTestSession) Get(key interface{}) interface{} { return s.values[key] }

func (s *oauthTestSession) Set(key interface{}, value interface{}) { s.values[key] = value }

func (s *oauthTestSession) Delete(key interface{}) { delete(s.values, key) }

func (s *oauthTestSession) Clear() { s.values = map[any]any{} }

func (s *oauthTestSession) AddFlash(value interface{}, vars ...string) {}

func (s *oauthTestSession) Flashes(vars ...string) []interface{} { return nil }

func (s *oauthTestSession) Options(sessions.Options) {}

func (s *oauthTestSession) Save() error { return nil }

func TestFindOrCreateOAuthUserPersistsInviter(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldRedisEnabled := common.RedisEnabled
	oldRegisterEnabled := common.RegisterEnabled
	oldNewUserQuota := common.QuotaForNewUser
	oldInviteeQuota := common.QuotaForInvitee
	oldInviterQuota := common.QuotaForInviter
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.RedisEnabled = oldRedisEnabled
		common.RegisterEnabled = oldRegisterEnabled
		common.QuotaForNewUser = oldNewUserQuota
		common.QuotaForInvitee = oldInviteeQuota
		common.QuotaForInviter = oldInviterQuota
	})

	model.DB, model.LOG_DB = db, db
	common.RedisEnabled = false
	common.RegisterEnabled = true
	common.QuotaForNewUser = 0
	common.QuotaForInvitee = 0
	common.QuotaForInviter = 0

	inviter := &model.User{
		Username: "inviter",
		AffCode:  "invite-code",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(inviter).Error)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/oauth/callback", nil)
	session := &oauthTestSession{values: map[any]any{"aff": inviter.AffCode}}

	user, err := findOrCreateOAuthUser(c, oauthTestProvider{}, &oauth.OAuthUser{
		ProviderUserID: "provider-user",
		Username:       "oauth-user",
	}, session)
	require.NoError(t, err)

	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	require.Equal(t, inviter.Id, stored.InviterId)
}
