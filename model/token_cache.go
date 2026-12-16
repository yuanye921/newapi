package model

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

const (
	invalidTokenNegativeCacheTTL = 15 * time.Second
	invalidTokenNegativeCacheMax = 4096
)

var (
	invalidTokenMu    sync.Mutex
	invalidTokenStore = make(map[string]int64)
)

func normalizeRawTokenKey(key string) string {
	return strings.TrimPrefix(strings.TrimSpace(key), "sk-")
}

func recordInvalidTokenNegativeCache(rawKey string) {
	rawKey = normalizeRawTokenKey(rawKey)
	if rawKey == "" {
		return
	}
	hmacKey := common.GenerateHMAC(rawKey)
	expUnix := time.Now().Add(invalidTokenNegativeCacheTTL).UnixNano()

	invalidTokenMu.Lock()
	if len(invalidTokenStore) >= invalidTokenNegativeCacheMax {
		now := time.Now().UnixNano()
		for k, exp := range invalidTokenStore {
			if exp <= now {
				delete(invalidTokenStore, k)
			}
		}
		if len(invalidTokenStore) >= invalidTokenNegativeCacheMax {
			invalidTokenStore = make(map[string]int64)
		}
	}
	invalidTokenStore[hmacKey] = expUnix
	invalidTokenMu.Unlock()

	if common.RedisEnabled && common.RDB != nil {
		_ = common.RedisSet(fmt.Sprintf("token_null:%s", hmacKey), "1", invalidTokenNegativeCacheTTL)
	}
}

func clearInvalidTokenNegativeCache(rawKey string) {
	rawKey = normalizeRawTokenKey(rawKey)
	if rawKey == "" {
		return
	}
	hmacKey := common.GenerateHMAC(rawKey)

	invalidTokenMu.Lock()
	delete(invalidTokenStore, hmacKey)
	invalidTokenMu.Unlock()

	if common.RedisEnabled && common.RDB != nil {
		_ = common.RedisDelKey(fmt.Sprintf("token_null:%s", hmacKey))
	}
}

func isInvalidTokenNegativeCached(rawKey string) bool {
	rawKey = normalizeRawTokenKey(rawKey)
	if rawKey == "" {
		return false
	}
	hmacKey := common.GenerateHMAC(rawKey)
	now := time.Now().UnixNano()

	invalidTokenMu.Lock()
	exp, exists := invalidTokenStore[hmacKey]
	if exists {
		if exp > now {
			invalidTokenMu.Unlock()
			return true
		}
		delete(invalidTokenStore, hmacKey)
	}
	invalidTokenMu.Unlock()

	if common.RedisEnabled && common.RDB != nil {
		val, err := common.RedisGet(fmt.Sprintf("token_null:%s", hmacKey))
		if err == nil && val == "1" {
			invalidTokenMu.Lock()
			if len(invalidTokenStore) < invalidTokenNegativeCacheMax {
				invalidTokenStore[hmacKey] = time.Now().Add(invalidTokenNegativeCacheTTL).UnixNano()
			}
			invalidTokenMu.Unlock()
			return true
		}
	}
	return false
}

func cacheSetToken(token Token) error {
	rawKey := normalizeRawTokenKey(token.Key)
	clearInvalidTokenNegativeCache(rawKey)
	if !common.RedisEnabled {
		return nil
	}
	epoch := uint64(0)
	snapSeq := uint64(0)
	if token.Id > 0 {
		epoch = bumpTokenCacheEpoch(token.Id)
		snapSeq = currentTokenMutationSeq(token.Id)
	}
	key := common.GenerateHMAC(rawKey)
	token.Clean()
	return common.RedisHSetObjPreserveFieldsWithMeta(
		fmt.Sprintf("token:%s", key),
		&token,
		time.Duration(common.RedisKeyCacheSeconds())*time.Second,
		epoch,
		epoch > 0,
		snapSeq,
		true,
	)
}

// cacheSetTokenPreserveQuota writes token to Redis while using HSETNX for RemainQuota and UsedQuota.
// Callers MUST pass a Token whose RemainQuota/UsedQuota already reflects any pending BatchUpdate delta
// (do NOT apply getPendingBatchDelta a second time here).
func cacheSetTokenPreserveQuota(token Token) error {
	return cacheSetTokenPreserveQuotaAtEpochAndSeq(token, currentTokenCacheEpoch(token.Id), currentTokenMutationSeq(token.Id))
}

func cacheSetTokenPreserveQuotaAtEpoch(token Token, epoch uint64) error {
	return cacheSetTokenPreserveQuotaAtEpochAndSeq(token, epoch, currentTokenMutationSeq(token.Id))
}

func cacheSetTokenPreserveQuotaAtEpochAndSeq(token Token, epoch uint64, snapSeq uint64) error {
	rawKey := normalizeRawTokenKey(token.Key)
	clearInvalidTokenNegativeCache(rawKey)
	if !common.RedisEnabled {
		return nil
	}
	key := common.GenerateHMAC(rawKey)
	token.Clean()
	return common.RedisHSetObjPreserveFieldsWithMeta(
		fmt.Sprintf("token:%s", key),
		&token,
		time.Duration(common.RedisKeyCacheSeconds())*time.Second,
		epoch,
		epoch > 0,
		snapSeq,
		true,
		constant.TokenFiledRemainQuota,
		"UsedQuota",
	)
}

func invalidateTokenCache(tokenId int, key string) error {
	if tokenId > 0 {
		bumpTokenCacheEpoch(tokenId)
	}
	return cacheDeleteToken(key)
}

func cacheDeleteToken(key string) error {
	rawKey := normalizeRawTokenKey(key)
	clearInvalidTokenNegativeCache(rawKey)
	hmacKey := common.GenerateHMAC(rawKey)
	redisKey := fmt.Sprintf("token:%s", hmacKey)
	common.ForgetQuotaHashProgress(redisKey)
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisInvalidateQuotaCache(redisKey)
}

func cacheIncrTokenQuota(tokenId int, key string, increment int64) error {
	return cacheIncrTokenQuotaAtSeq(tokenId, key, increment, 0)
}

func cacheIncrTokenQuotaAtSeq(tokenId int, key string, increment int64, opSeq uint64) error {
	if !common.RedisEnabled {
		return nil
	}
	minEpoch := uint64(0)
	if tokenId > 0 {
		minEpoch = currentTokenCacheEpoch(tokenId)
	}
	hmacKey := common.GenerateHMAC(normalizeRawTokenKey(key))
	redisKey := fmt.Sprintf("token:%s", hmacKey)
	exists, err := common.RedisHIncrByTwoFieldsWithEpochAndSeq(
		redisKey,
		constant.TokenFiledRemainQuota,
		increment,
		"UsedQuota",
		-increment,
		minEpoch,
		opSeq,
	)
	if err != nil {
		return err
	}
	if !exists && tokenId > 0 {
		bumpTokenCacheEpoch(tokenId)
	}
	return nil
}

func cacheDecrTokenQuota(tokenId int, key string, decrement int64) error {
	return cacheIncrTokenQuotaAtSeq(tokenId, key, -decrement, 0)
}

func cacheDecrTokenQuotaAtSeq(tokenId int, key string, decrement int64, opSeq uint64) error {
	return cacheIncrTokenQuotaAtSeq(tokenId, key, -decrement, opSeq)
}

func cacheAtomicDecrTokenQuota(tokenId int, key string, decrement int64, enforceFloor bool) (int, int64, error) {
	return cacheAtomicDecrTokenQuotaWithMin(tokenId, key, decrement, enforceFloor, 0)
}

func cacheAtomicDecrTokenQuotaWithMin(tokenId int, key string, decrement int64, enforceFloor bool, minAfter int64) (int, int64, error) {
	if !common.RedisEnabled {
		return common.RedisQuotaCacheMiss, 0, fmt.Errorf("redis is not enabled")
	}
	minEpoch := uint64(0)
	if tokenId > 0 {
		minEpoch = currentTokenCacheEpoch(tokenId)
	}
	hmacKey := common.GenerateHMAC(normalizeRawTokenKey(key))
	return common.RedisAtomicDecrHashQuotaWithReplicaGuard(
		fmt.Sprintf("token:%s", hmacKey),
		constant.TokenFiledRemainQuota,
		decrement,
		enforceFloor,
		minAfter,
		"UsedQuota",
		"Status",
		strconv.Itoa(common.TokenStatusEnabled),
		minEpoch,
		tokenId > 0 && hasLocalPendingOrInFlight(BatchUpdateTypeTokenQuota, tokenId),
	)
}

func cacheSetTokenField(key string, field string, value string) error {
	if !common.RedisEnabled {
		return nil
	}
	hmacKey := common.GenerateHMAC(normalizeRawTokenKey(key))
	return common.RedisHSetField(fmt.Sprintf("token:%s", hmacKey), field, value)
}

// CacheGetTokenByKey 从缓存中获取 token，如果缓存中不存在，则从数据库中获取
func cacheGetTokenByKey(key string) (*Token, error) {
	rawKey := normalizeRawTokenKey(key)
	hmacKey := common.GenerateHMAC(rawKey)
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	redisKey := fmt.Sprintf("token:%s", hmacKey)
	var token Token
	rawEpoch, err := common.RedisHGetObjWithEpoch(redisKey, &token)
	if err != nil {
		return nil, err
	}
	if token.Id > 0 && rawEpoch != "" && rawEpoch != "mutated" {
		if ep, parseErr := strconv.ParseUint(rawEpoch, 10, 64); parseErr == nil && ep < currentTokenCacheEpoch(token.Id) {
			_ = common.RedisInvalidateQuotaCache(redisKey)
			return nil, fmt.Errorf("stale token cache epoch %d < %d", ep, currentTokenCacheEpoch(token.Id))
		}
	}
	token.Key = rawKey
	return &token, nil
}
