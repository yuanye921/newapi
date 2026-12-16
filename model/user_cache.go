package model

import (
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"

	"github.com/gin-gonic/gin"
)

// UserBase struct remains the same as it represents the cached data structure
type UserBase struct {
	Id       int    `json:"id"`
	Group    string `json:"group"`
	Email    string `json:"email"`
	Quota    int    `json:"quota"`
	Status   int    `json:"status"`
	Username string `json:"username"`
	Setting  string `json:"setting"`
}

func (user *UserBase) WriteContext(c *gin.Context) {
	common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
	common.SetContextKey(c, constant.ContextKeyUserQuota, user.Quota)
	common.SetContextKey(c, constant.ContextKeyUserStatus, user.Status)
	common.SetContextKey(c, constant.ContextKeyUserEmail, user.Email)
	common.SetContextKey(c, constant.ContextKeyUserName, user.Username)
	common.SetContextKey(c, constant.ContextKeyUserSetting, user.GetSetting())
}

func (user *UserBase) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := common.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog("failed to unmarshal setting: " + err.Error())
		}
	}
	return setting
}

// getUserCacheKey returns the key for user cache
func getUserCacheKey(userId int) string {
	return fmt.Sprintf("user:%d", userId)
}

// invalidateUserCache clears user cache and bumps its cache epoch so in-flight pre-invalidation refills cannot clobber newer state.
func invalidateUserCache(userId int) error {
	bumpUserCacheEpoch(userId)
	key := getUserCacheKey(userId)
	common.ForgetQuotaHashProgress(key)
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisInvalidateQuotaCache(key)
}

// InvalidateUserCache is the exported version of invalidateUserCache.
// 供 controller 等上层包在用户状态变更（如禁用、删除、角色变更）后主动清理缓存。
func InvalidateUserCache(userId int) error {
	if err := invalidateUserCache(userId); err != nil {
		markUserRedisDirty(userId)
		return err
	}
	clearUserRedisDirty(userId)
	return nil
}

// The wallet can be credited even if the commit reply is lost. Invalidate
// the old snapshot on either outcome without attempting another credit.
func invalidateWalletAfterCredit(userID int) {
	if userID <= 0 {
		return
	}
	getOrInitSeqCounter(&userMutationSeqs, userID).Add(2)
	if common.RedisEnabled {
		_ = InvalidateUserCache(userID)
	}
}

func populateUserBaseCache(baseUser *UserBase) error {
	if baseUser == nil {
		return nil
	}
	return populateUserBaseCacheAtEpochAndSeq(baseUser, currentUserCacheEpoch(baseUser.Id), currentUserMutationSeq(baseUser.Id))
}

func populateUserBaseCacheAtEpoch(baseUser *UserBase, epoch uint64) error {
	if baseUser == nil {
		return nil
	}
	return populateUserBaseCacheAtEpochAndSeq(baseUser, epoch, currentUserMutationSeq(baseUser.Id))
}

func populateUserBaseCacheAtEpochAndSeq(baseUser *UserBase, epoch uint64, snapSeq uint64) error {
	if !common.RedisEnabled || baseUser == nil {
		return nil
	}
	return common.RedisHSetObjPreserveFieldsWithMeta(
		getUserCacheKey(baseUser.Id),
		baseUser,
		time.Duration(common.RedisKeyCacheSeconds())*time.Second,
		epoch,
		epoch > 0,
		snapSeq,
		true,
		"Quota",
	)
}

func populateUserCache(user User) error {
	if !common.RedisEnabled {
		return nil
	}
	baseUser := user.ToBaseUser()
	baseUser.Quota += getPendingBatchDelta(BatchUpdateTypeUserQuota, user.Id)
	return populateUserBaseCache(baseUser)
}

// If a write lost its commit reply, discard both snapshots while preserving
// the original database error. Successful profile edits only affect the user.
func finishUserWrite(userID int, writeErr error) error {
	if !common.RedisEnabled || userID <= 0 {
		return writeErr
	}
	cacheErr := InvalidateUserCache(userID)
	if writeErr == nil {
		return cacheErr
	}
	if err := InvalidateUserTokensCache(userID); err != nil {
		common.SysError(fmt.Sprintf("failed to invalidate token caches after user %d write: %v", userID, err))
	}
	return writeErr
}

// GetUserCache gets complete user cache from hash
func GetUserCache(userId int) (userCache *UserBase, err error) {
	// Try getting from Redis first
	if isUserRedisDirty(userId) {
		if delErr := invalidateUserCache(userId); delErr == nil {
			clearUserRedisDirty(userId)
		}
	}
	if !isUserRedisDirty(userId) {
		userCache, err = cacheGetUserBase(userId)
		if err == nil {
			return userCache, nil
		}
	}

	// If Redis fails or dirty, get consistent snapshot from DB tagged with the current epoch and mutation sequence
	fill := common.BeginQuotaCacheFill(getUserCacheKey(userId))
	readEpoch := currentUserCacheEpoch(userId)
	userCache, snapSeq, err := readConsistentUserBaseSnapshot(userId)
	if err != nil {
		return nil, err
	}
	if common.RedisEnabled && !isUserRedisDirty(userId) {
		fill.Queue(userCache, readEpoch, snapSeq, quotaSnapshotGuard(userId, false, readEpoch, snapSeq), "Quota")
	}
	return userCache, nil
}

func cacheGetUserBase(userId int) (*UserBase, error) {
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	var userCache UserBase
	key := getUserCacheKey(userId)
	rawEpoch, err := common.RedisHGetObjWithEpoch(key, &userCache)
	if err != nil {
		return nil, err
	}
	if rawEpoch != "" && rawEpoch != "mutated" {
		if ep, parseErr := strconv.ParseUint(rawEpoch, 10, 64); parseErr == nil && ep < currentUserCacheEpoch(userId) {
			_ = common.RedisInvalidateQuotaCache(key)
			return nil, fmt.Errorf("stale user cache epoch %d < %d", ep, currentUserCacheEpoch(userId))
		}
	}
	return &userCache, nil
}

// Add atomic quota operations using hash fields
func cacheIncrUserQuota(userId int, delta int64) error {
	return cacheIncrUserQuotaAtSeq(userId, delta, 0)
}

func cacheIncrUserQuotaAtSeq(userId int, delta int64, opSeq uint64) error {
	if !common.RedisEnabled {
		return nil
	}
	exists, err := common.RedisHIncrByWithEpochAndSeq(getUserCacheKey(userId), "Quota", delta, currentUserCacheEpoch(userId), opSeq)
	if err != nil {
		return err
	}
	if !exists && userId > 0 {
		bumpUserCacheEpoch(userId)
	}
	return nil
}

func cacheDecrUserQuota(userId int, delta int64) error {
	return cacheIncrUserQuotaAtSeq(userId, -delta, 0)
}

func cacheDecrUserQuotaAtSeq(userId int, delta int64, opSeq uint64) error {
	return cacheIncrUserQuotaAtSeq(userId, -delta, opSeq)
}

func cacheAtomicDecrUserQuota(userId int, delta int64) (int, int64, error) {
	return cacheAtomicDecrUserQuotaWithMin(userId, delta, 0)
}

func cacheAtomicDecrUserQuotaWithMin(userId int, delta int64, minAfter int64) (int, int64, error) {
	if !common.RedisEnabled {
		return common.RedisQuotaCacheMiss, 0, fmt.Errorf("redis is not enabled")
	}
	return common.RedisAtomicDecrHashQuotaWithReplicaGuard(
		getUserCacheKey(userId),
		"Quota",
		delta,
		true,
		minAfter,
		"",
		"",
		"",
		currentUserCacheEpoch(userId),
		userId > 0 && hasLocalPendingOrInFlight(BatchUpdateTypeUserQuota, userId),
	)
}

// Helper functions to get individual fields if needed
func getUserGroupCache(userId int) (string, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Group, nil
}

func getUserQuotaCache(userId int) (int, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return 0, err
	}
	return cache.Quota, nil
}

func getUserStatusCache(userId int) (int, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return 0, err
	}
	return cache.Status, nil
}

func getUserNameCache(userId int) (string, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Username, nil
}

func getUserSettingCache(userId int) (dto.UserSetting, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return dto.UserSetting{}, err
	}
	return cache.GetSetting(), nil
}

// New functions for individual field updates
func updateUserStatusCache(userId int, status bool) error {
	if !common.RedisEnabled {
		return nil
	}
	statusInt := common.UserStatusEnabled
	if !status {
		statusInt = common.UserStatusDisabled
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Status", fmt.Sprintf("%d", statusInt))
}

func updateUserQuotaCache(userId int, quota int) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Quota", fmt.Sprintf("%d", quota))
}

func updateUserGroupCache(userId int, group string) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Group", group)
}

func UpdateUserGroupCache(userId int, group string) error {
	if err := updateUserGroupCache(userId, group); err != nil {
		markUserRedisDirty(userId)
		return err
	}
	return nil
}

func updateUserEmailCache(userId int, email string) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Email", email)
}

func updateUserNameCache(userId int, username string) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Username", username)
}

func updateUserSettingCache(userId int, setting string) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Setting", setting)
}

// GetUserLanguage returns the user's language preference from cache
// Uses the existing GetUserCache mechanism for efficiency
func GetUserLanguage(userId int) string {
	userCache, err := GetUserCache(userId)
	if err != nil {
		return ""
	}
	return userCache.GetSetting().Language
}
