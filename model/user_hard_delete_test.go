package model

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestHardDeletePurgesOnlyTargetAuthenticationData(t *testing.T) {
	for _, byID := range []bool{false, true} {
		t.Run(fmt.Sprintf("by_id_%t", byID), func(t *testing.T) {
			setupUserUpdateTestState(t)
			require.NoError(t, DB.AutoMigrate(&TwoFA{}, &TwoFABackupCode{}, &PasskeyCredential{}))
			for _, table := range []any{&TwoFA{}, &TwoFABackupCode{}, &PasskeyCredential{}} {
				t.Cleanup(func() { require.NoError(t, DB.Unscoped().Where("user_id IN ?", []int{8101, 8102}).Delete(table).Error) })
			}
			for _, id := range []int{8101, 8102} {
				require.NoError(t, DB.Create(&User{Id: id, Username: fmt.Sprintf("delete-%d", id), AffCode: fmt.Sprint(id)}).Error)
				require.NoError(t, DB.Create(&Token{UserId: id, Key: fmt.Sprintf("key-%d", id)}).Error)
				require.NoError(t, DB.Create(&TwoFA{UserId: id, Secret: "test-secret"}).Error)
				require.NoError(t, DB.Create(&TwoFABackupCode{UserId: id, CodeHash: "test-hash"}).Error)
				require.NoError(t, DB.Create(&PasskeyCredential{UserID: id, CredentialID: fmt.Sprintf("credential-%d", id), PublicKey: "test-key"}).Error)
				require.NoError(t, DB.Create(&UserOAuthBinding{UserId: id, ProviderId: 1, ProviderUserId: fmt.Sprint(id)}).Error)
			}
			// Previously soft-deleted credentials must be removed too.
			require.NoError(t, DB.Where("user_id = ?", 8101).Delete(&TwoFABackupCode{}).Error)
			user := User{Id: 8101}
			if byID {
				require.NoError(t, HardDeleteUserById(user.Id))
			} else {
				require.NoError(t, user.HardDelete())
			}
			for _, table := range []any{&Token{}, &TwoFA{}, &TwoFABackupCode{}, &PasskeyCredential{}, &UserOAuthBinding{}} {
				var count int64
				require.NoError(t, DB.Unscoped().Model(table).Where("user_id = ?", 8101).Count(&count).Error)
				assert.Zero(t, count, "%T", table)
				require.NoError(t, DB.Unscoped().Model(table).Where("user_id = ?", 8102).Count(&count).Error)
				assert.EqualValues(t, 1, count, "%T", table)
			}
			assert.ErrorIs(t, DB.Unscoped().First(&User{}, 8101).Error, gorm.ErrRecordNotFound)
			require.NoError(t, DB.First(&User{}, 8102).Error)
		})
	}
}

func TestHardDeleteRollsBackAuthenticationCleanup(t *testing.T) {
	setupUserUpdateTestState(t)
	require.NoError(t, DB.AutoMigrate(&TwoFA{}, &TwoFABackupCode{}, &PasskeyCredential{}))
	require.NoError(t, DB.Create(&User{Id: 8103, Username: "delete-rollback"}).Error)
	require.NoError(t, DB.Create(&Token{UserId: 8103, Key: "rollback-token"}).Error)
	require.NoError(t, DB.Create(&UserOAuthBinding{UserId: 8103, ProviderId: 1, ProviderUserId: "rollback"}).Error)
	require.NoError(t, DB.Exec(`CREATE TRIGGER reject_user_delete BEFORE DELETE ON users BEGIN SELECT RAISE(ABORT, 'test delete failure'); END`).Error)
	t.Cleanup(func() { require.NoError(t, DB.Exec("DROP TRIGGER reject_user_delete").Error) })
	require.Error(t, HardDeleteUserById(8103))
	require.NoError(t, DB.First(&User{}, 8103).Error)
	for _, table := range []any{&Token{}, &UserOAuthBinding{}} {
		var count int64
		require.NoError(t, DB.Model(table).Where("user_id = ?", 8103).Count(&count).Error)
		assert.EqualValues(t, 1, count)
	}
}
