package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BatchUpdateTypeUserQuota = iota
	BatchUpdateTypeTokenQuota
	BatchUpdateTypeUsedQuota
	BatchUpdateTypeChannelUsedQuota
	BatchUpdateTypeRequestCount
	BatchUpdateTypeCount // if you add a new type, you need to add a new map and a new lock
)

// BatchUpdateRecord provides database-level idempotency for batched quota/usage updates
// so post-commit application crashes or panics never double-apply an already-committed delta.
type BatchUpdateRecord struct {
	BatchId       string `json:"batch_id" gorm:"primaryKey;type:varchar(64)"`
	Payload       string `json:"payload" gorm:"type:varchar(191)"`
	SkippedTarget string `json:"skipped_target,omitempty" gorm:"type:varchar(96)"`
	CreatedAt     int64  `json:"created_at" gorm:"index"`
}

// BatchDirtyCacheRecord mirrors pending Redis cache invalidations in DB as a fallback
// if filesystem dirty-cache journal persistence encounters an I/O failure during an outage.
type BatchDirtyCacheRecord struct {
	Kind      string `json:"kind" gorm:"primaryKey;type:varchar(16)"`
	TargetId  int    `json:"target_id" gorm:"primaryKey;autoIncrement:false"`
	CacheKey  string `json:"cache_key,omitempty" gorm:"type:varchar(80)"`
	UpdatedAt int64  `json:"updated_at"`
}

type batchFlushItem struct {
	BatchId        string                    `json:"batch_id"`
	Kind           string                    `json:"kind"`
	RefundGroup    string                    `json:"refund_group,omitempty"`
	TargetId       int                       `json:"target_id"`
	QuotaDelta     int                       `json:"quota_delta"`
	UsedDelta      int                       `json:"used_delta"`
	RequestDelta   int                       `json:"request_delta"`
	SharedQuota    bool                      `json:"shared_quota,omitempty"`
	Cancellation   *subscriptionCancellation `json:"cancellation,omitempty"`
	TaskAdjustment *taskQuotaAdjustment      `json:"task_adjustment,omitempty"`
}

const (
	batchItemKindToken        = "token"
	batchItemKindChannel      = "channel"
	batchItemKindUser         = "user"
	batchItemKindSubscription = "subscription"
	batchItemKindCancel       = "subscription_cancel"
	batchItemKindVoid         = "void"
	batchSettingKeyID         = "newapi:batch_id"
	batchSettingKeyPayload    = "newapi:batch_payload"
	batchSettingKeyTxHold     = "newapi:batch_tx_holder"
)

var (
	errBatchAlreadyCommitted = errors.New("batch update record already committed")
	errBatchPayloadConflict  = errors.New("batch update record payload conflict with previously committed receipt")
	errBatchTargetNotFound   = errors.New("batch update target row not found")
)

var (
	batchUpdateStores  []map[int]int
	batchUpdateLocks   []sync.Mutex
	batchItemsMu       sync.Mutex
	batchInFlightItems []batchFlushItem
	batchUpdateExecMu  sync.Mutex

	batchCommitSeq    atomic.Uint64
	batchPruneCounter atomic.Uint64
	batchDBInitMu     sync.Mutex
	batchDBInitMap    sync.Map // map[*sql.DB]bool

	redisDirtyMu            sync.RWMutex
	redisDirtyPersistMu     sync.Mutex
	redisDirtyUsers         = make(map[int]bool)
	redisDirtyTokens        = make(map[int]bool)
	redisDirtyTokenKeys     = make(map[int]string)
	redisDirtyCorrupt       atomic.Bool
	redisAllCacheUntrusted  atomic.Bool
	redisMirrorReadFailed   atomic.Bool
	redisMirrorWriteFailed  atomic.Bool
	userCacheEpochs         sync.Map // map[int]*atomic.Uint64
	tokenCacheEpochs        sync.Map // map[int]*atomic.Uint64
	userMutationSeqs        sync.Map // map[int]*atomic.Uint64 (seqlock: odd = direct DB write in progress, even = committed)
	tokenMutationSeqs       sync.Map // map[int]*atomic.Uint64
	inFlightHoldsMu         sync.RWMutex
	inFlightUserRedisHolds  = make(map[int]int)
	inFlightTokenRedisHolds = make(map[int]int)
	corruptJournalsMu       sync.RWMutex
	corruptJournalPaths     = make(map[string]bool)
)

// Sharded locks to serialize non-Redis in-memory BatchUpdate pre-consume checks.
var atomicQuotaShardLocks [64]sync.Mutex

// Separate sharded locks to serialize direct-DB Increase/Decrease seqlock transitions on the same entity without blocking readers or Redis I/O.
var directMutationShardLocks [64]sync.Mutex

func lockQuotaShard(id int) *sync.Mutex {
	idx := id % len(atomicQuotaShardLocks)
	if idx < 0 {
		idx = -idx
	}
	mu := &atomicQuotaShardLocks[idx]
	mu.Lock()
	return mu
}

func lockDirectMutationShard(id int) *sync.Mutex {
	idx := id % len(directMutationShardLocks)
	if idx < 0 {
		idx = -idx
	}
	mu := &directMutationShardLocks[idx]
	mu.Lock()
	return mu
}

func getOrInitSeqCounter(m *sync.Map, id int) *atomic.Uint64 {
	if v, ok := m.Load(id); ok {
		return v.(*atomic.Uint64)
	}
	fresh := &atomic.Uint64{}
	actual, _ := m.LoadOrStore(id, fresh)
	return actual.(*atomic.Uint64)
}

func currentUserMutationSeq(userId int) uint64 {
	return getOrInitSeqCounter(&userMutationSeqs, userId).Load()
}

func currentTokenMutationSeq(tokenId int) uint64 {
	return getOrInitSeqCounter(&tokenMutationSeqs, tokenId).Load()
}

func runDirectQuotaMutation(counters *sync.Map, id int, fn func() error) (seq uint64, err error) {
	mu := lockDirectMutationShard(id)
	defer mu.Unlock()
	ctr := getOrInitSeqCounter(counters, id)
	ctr.Add(1)
	// Restore the even state before unlocking, including when a DB callback panics.
	defer func() { seq = ctr.Add(1) }()
	err = fn()
	return
}

func runWithDirectUserMutationSeq(userId int, fn func() error) (uint64, error) {
	return runDirectQuotaMutation(&userMutationSeqs, userId, fn)
}

func runWithDirectTokenMutationSeq(tokenId int, fn func() error) (uint64, error) {
	return runDirectQuotaMutation(&tokenMutationSeqs, tokenId, fn)
}

func addUserInFlightRedisHold(userId, quota int) bool {
	if userId <= 0 || quota <= 0 {
		return false
	}
	inFlightHoldsMu.Lock()
	inFlightUserRedisHolds[userId] += quota
	inFlightHoldsMu.Unlock()
	return true
}

func addTokenInFlightRedisHold(tokenId, quota int) bool {
	if tokenId <= 0 || quota <= 0 {
		return false
	}
	inFlightHoldsMu.Lock()
	inFlightTokenRedisHolds[tokenId] += quota
	inFlightHoldsMu.Unlock()
	return true
}

func releaseUserInFlightRedisHold(userId int, quota int) {
	if userId <= 0 || quota <= 0 {
		return
	}
	inFlightHoldsMu.Lock()
	cur := inFlightUserRedisHolds[userId] - quota
	if cur <= 0 {
		delete(inFlightUserRedisHolds, userId)
	} else {
		inFlightUserRedisHolds[userId] = cur
	}
	inFlightHoldsMu.Unlock()
}

func getUserInFlightRedisHold(userId int) int {
	inFlightHoldsMu.RLock()
	v := inFlightUserRedisHolds[userId]
	inFlightHoldsMu.RUnlock()
	return v
}

func releaseTokenInFlightRedisHold(tokenId int, quota int) {
	if tokenId <= 0 || quota <= 0 {
		return
	}
	inFlightHoldsMu.Lock()
	cur := inFlightTokenRedisHolds[tokenId] - quota
	if cur <= 0 {
		delete(inFlightTokenRedisHolds, tokenId)
	} else {
		inFlightTokenRedisHolds[tokenId] = cur
	}
	inFlightHoldsMu.Unlock()
}

func getTokenInFlightRedisHold(tokenId int) int {
	inFlightHoldsMu.RLock()
	v := inFlightTokenRedisHolds[tokenId]
	inFlightHoldsMu.RUnlock()
	return v
}

func getOrInitCacheEpochCounter(m *sync.Map, id int) *atomic.Uint64 {
	if v, ok := m.Load(id); ok {
		return v.(*atomic.Uint64)
	}
	fresh := &atomic.Uint64{}
	fresh.Store(1)
	actual, _ := m.LoadOrStore(id, fresh)
	return actual.(*atomic.Uint64)
}

func currentUserCacheEpoch(userId int) uint64 {
	return getOrInitCacheEpochCounter(&userCacheEpochs, userId).Load()
}

func bumpUserCacheEpoch(userId int) uint64 {
	return getOrInitCacheEpochCounter(&userCacheEpochs, userId).Add(1)
}

func currentTokenCacheEpoch(tokenId int) uint64 {
	return getOrInitCacheEpochCounter(&tokenCacheEpochs, tokenId).Load()
}

func bumpTokenCacheEpoch(tokenId int) uint64 {
	return getOrInitCacheEpochCounter(&tokenCacheEpochs, tokenId).Add(1)
}

func markCorruptJournalPath(path string) {
	corruptJournalsMu.Lock()
	corruptJournalPaths[path] = true
	corruptJournalsMu.Unlock()
}

func clearCorruptJournalPath(path string) {
	corruptJournalsMu.Lock()
	delete(corruptJournalPaths, path)
	corruptJournalsMu.Unlock()
}

func isCorruptJournalPath(path string) bool {
	corruptJournalsMu.RLock()
	c := corruptJournalPaths[path]
	corruptJournalsMu.RUnlock()
	return c
}

func hasAnyCorruptJournalPath() bool {
	corruptJournalsMu.RLock()
	n := len(corruptJournalPaths)
	corruptJournalsMu.RUnlock()
	return n > 0 || batchJournalCorrupt.Load() || batchPendingSidecarCorrupt.Load() || redisDirtyCorrupt.Load()
}

type replayCacheTarget struct {
	kind string
	id   int
}

// Only recovered records need to pin a dirty marker across retries. Track
// receipt IDs so loading the same journal twice cannot leave a permanent pin.
var pendingCacheReplays = make(map[replayCacheTarget]map[string]struct{})

type redisDirtyCacheJournal struct {
	Users          []int          `json:"users,omitempty"`
	Tokens         []int          `json:"tokens,omitempty"`
	TokenCacheKeys map[int]string `json:"token_cache_keys,omitempty"`
}

func getRedisDirtyJournalPath() string {
	return getBatchJournalPath() + ".dirty_cache"
}

// The last copy of a token's cache address must survive even if the process
// exits between committing a hard delete and attempting Redis invalidation.
func rememberDeletedTokenCaches(tx *gorm.DB, tokens []Token) error {
	records := make([]BatchDirtyCacheRecord, 0, len(tokens))
	for _, token := range tokens {
		if token.Key != "" {
			records = append(records, BatchDirtyCacheRecord{
				Kind: batchItemKindToken, TargetId: token.Id, UpdatedAt: common.GetTimestamp(),
				CacheKey: "token:" + common.GenerateHMAC(normalizeRawTokenKey(token.Key)),
			})
		}
	}
	if len(records) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "kind"}, {Name: "target_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"updated_at", "cache_key"}),
	}).CreateInBatches(&records, 100).Error
}

func upsertDirtyCacheDBRecord(kind string, targetId int) error {
	if DB == nil || targetId <= 0 {
		return nil
	}
	ensureBatchIdempotencyReady(DB)
	rec := BatchDirtyCacheRecord{
		Kind:      kind,
		TargetId:  targetId,
		UpdatedAt: common.GetTimestamp(),
	}
	updates := []string{"updated_at"}
	if kind == batchItemKindToken {
		redisDirtyMu.RLock()
		rec.CacheKey = redisDirtyTokenKeys[targetId]
		redisDirtyMu.RUnlock()
		if rec.CacheKey != "" {
			updates = append(updates, "cache_key")
		}
	}
	err := DB.Session(&gorm.Session{NewDB: true}).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "kind"}, {Name: "target_id"}},
			DoUpdates: clause.AssignmentColumns(updates),
		}).
		Create(&rec).Error
	if err != nil {
		redisMirrorWriteFailed.Store(true)
		batchLastErrVal.Store("failed to save cache invalidation record")
		common.SysError("failed to save cache invalidation record: " + err.Error())
		return err
	}
	return nil
}

func deleteDirtyCacheDBRecord(kind string, targetId int) error {
	if DB == nil || targetId <= 0 {
		return nil
	}
	ensureBatchIdempotencyReady(DB)
	if err := DB.Session(&gorm.Session{NewDB: true}).Where("kind = ? AND target_id = ?", kind, targetId).Delete(&BatchDirtyCacheRecord{}).Error; err != nil {
		redisMirrorWriteFailed.Store(true)
		batchLastErrVal.Store("failed to remove cache invalidation record")
		common.SysError("failed to remove cache invalidation record: " + err.Error())
		return err
	}
	return nil
}

func snapshotRedisDirtyIDs() ([]int, []int) {
	redisDirtyMu.RLock()
	users := make([]int, 0, len(redisDirtyUsers))
	for uid := range redisDirtyUsers {
		if uid > 0 {
			users = append(users, uid)
		}
	}
	tokens := make([]int, 0, len(redisDirtyTokens))
	for tid := range redisDirtyTokens {
		if tid > 0 {
			tokens = append(tokens, tid)
		}
	}
	redisDirtyMu.RUnlock()
	sort.Ints(users)
	sort.Ints(tokens)
	return users, tokens
}

func persistRedisDirtyState() error {
	redisDirtyPersistMu.Lock()
	defer redisDirtyPersistMu.Unlock()
	return persistRedisDirtyStateLocked()
}

func syncDirtyCacheEntity(kind string, targetId int) {
	if targetId <= 0 {
		return
	}
	redisDirtyPersistMu.Lock()
	defer redisDirtyPersistMu.Unlock()

	redisDirtyMu.RLock()
	var isDirty bool
	if kind == batchItemKindUser {
		isDirty = redisDirtyUsers[targetId]
	} else {
		isDirty = redisDirtyTokens[targetId]
	}
	redisDirtyMu.RUnlock()

	var dbErr error
	if isDirty {
		dbErr = upsertDirtyCacheDBRecord(kind, targetId)
	} else {
		dbErr = deleteDirtyCacheDBRecord(kind, targetId)
	}
	fileErr := persistRedisDirtyStateLocked()
	if dbErr == nil && fileErr == nil {
		redisMirrorWriteFailed.Store(false)
	}
}

func persistRedisDirtyStateLocked() error {

	users, tokens := snapshotRedisDirtyIDs()
	dirtyPath := getRedisDirtyJournalPath()
	if len(users) == 0 && len(tokens) == 0 {
		if redisDirtyCorrupt.Load() {
			return nil
		}
		if rmErr := os.Remove(dirtyPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			batchLastErrVal.Store("failed to remove dirty redis cache journal")
			return rmErr
		}
		return nil
	}
	if redisDirtyCorrupt.Load() {
		return fmt.Errorf("corrupt dirty redis cache journal preserved at %s", dirtyPath)
	}
	payload := redisDirtyCacheJournal{
		Users:  users,
		Tokens: tokens,
	}
	redisDirtyMu.RLock()
	payload.TokenCacheKeys = make(map[int]string, len(redisDirtyTokenKeys))
	for id, key := range redisDirtyTokenKeys {
		payload.TokenCacheKeys[id] = key
	}
	redisDirtyMu.RUnlock()
	data, err := common.Marshal(payload)
	if err != nil {
		batchLastErrVal.Store("failed to marshal dirty redis cache journal")
		return err
	}
	if mkErr := os.MkdirAll(filepath.Dir(dirtyPath), 0700); mkErr != nil {
		batchLastErrVal.Store("failed to create dirty redis cache journal dir")
		return mkErr
	}
	tmpPath := dirtyPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0600); err != nil {
		batchLastErrVal.Store("failed to write dirty redis cache journal")
		return err
	}
	if err := os.Rename(tmpPath, dirtyPath); err != nil {
		_ = os.Remove(tmpPath)
		batchLastErrVal.Store("failed to commit dirty redis cache journal")
		return err
	}
	return nil
}

func flushDirtyRedisCacheWithErr() error {
	if redisAllCacheUntrusted.Load() && common.RedisEnabled {
		if purgeErr := common.RedisPurgeQuotaCaches(); purgeErr == nil {
			redisAllCacheUntrusted.Store(false)
		}
	}
	users, tokens := snapshotRedisDirtyIDs()
	if len(users) == 0 && len(tokens) == 0 {
		return persistRedisDirtyState()
	}
	if common.RedisEnabled {
		for _, uid := range users {
			if delErr := invalidateUserCache(uid); delErr == nil {
				clearUserRedisDirty(uid)
			}
		}
		for _, tid := range tokens {
			retryTokenCacheInvalidation(tid)
		}
	}
	return persistRedisDirtyState()
}

// Hard deletion can remove the last database copy of the token. Only
// the already derived Redis key may be recorded in the recovery journal.
func retryTokenCacheInvalidation(id int) {
	redisDirtyMu.RLock()
	key := redisDirtyTokenKeys[id]
	redisDirtyMu.RUnlock()
	if key != "" {
		bumpTokenCacheEpoch(id)
		common.ForgetQuotaHashProgress(key)
		if common.RedisInvalidateQuotaCache(key) == nil {
			clearTokenRedisDirty(id)
		}
		return
	}
	if DB != nil {
		var token Token
		if err := DB.Unscoped().Select(commonKeyCol).First(&token, id).Error; err == nil && token.Key != "" {
			if invalidateTokenCache(id, token.Key) == nil {
				clearTokenRedisDirty(id)
			}
		}
	}
}

func validTokenCacheKey(key string) bool {
	if !strings.HasPrefix(key, "token:") || len(key) != len("token:")+sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(key[len("token:"):])
	return err == nil
}

func isolateUntrustedRedisCache() {
	redisAllCacheUntrusted.Store(true)
	if common.RedisEnabled {
		if err := common.RedisPurgeQuotaCaches(); err == nil {
			redisAllCacheUntrusted.Store(false)
		}
	}
}

func ensureRedisCacheTrusted() bool {
	if redisMirrorReadFailed.Load() {
		return false
	}
	if !redisAllCacheUntrusted.Load() {
		// Legacy hashes without an owner tag cannot be purged safely.
		return !redisDirtyCorrupt.Load()
	}
	if !common.RedisEnabled {
		return false
	}
	if err := common.RedisPurgeQuotaCaches(); err != nil {
		return false
	}
	redisAllCacheUntrusted.Store(false)
	return !redisDirtyCorrupt.Load()
}

// A failed query is not evidence that the invalidation list is empty.
// Keep reads on the database until every affected ID has been marked.
func loadDirtyCacheMirror() error {
	if DB == nil {
		redisMirrorReadFailed.Store(true)
		return errors.New("database unavailable for cache recovery")
	}
	ensureBatchIdempotencyReady(DB)
	var records []BatchDirtyCacheRecord
	if err := DB.Session(&gorm.Session{NewDB: true}).Find(&records).Error; err != nil {
		redisMirrorReadFailed.Store(true)
		batchLastErrVal.Store("failed to read cache invalidation records")
		return fmt.Errorf("failed to read cache invalidation records: %w", err)
	}
	redisDirtyMu.Lock()
	for _, rec := range records {
		if rec.TargetId <= 0 {
			continue
		}
		switch rec.Kind {
		case batchItemKindUser:
			bumpUserCacheEpoch(rec.TargetId)
			redisDirtyUsers[rec.TargetId] = true
		case batchItemKindToken:
			bumpTokenCacheEpoch(rec.TargetId)
			redisDirtyTokens[rec.TargetId] = true
			if validTokenCacheKey(rec.CacheKey) {
				redisDirtyTokenKeys[rec.TargetId] = rec.CacheKey
			}
		}
	}
	redisDirtyMu.Unlock()
	redisMirrorReadFailed.Store(false)
	return nil
}

// RecoverDirtyRedisCache also runs in direct-write mode, which shares the same cache.
func RecoverDirtyRedisCache() error {
	var recoverErr error
	dirtyPath := getRedisDirtyJournalPath()
	data, err := os.ReadFile(dirtyPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			redisDirtyCorrupt.Store(true)
			markCorruptJournalPath(dirtyPath)
			batchLastErrVal.Store("failed to read dirty redis cache journal")
			isolateUntrustedRedisCache()
			recoverErr = fmt.Errorf("failed to read dirty redis cache journal %s: %w", dirtyPath, err)
		} else if _, tmpErr := os.Stat(dirtyPath + ".tmp"); tmpErr == nil {
			isolateUntrustedRedisCache()
		}
	} else if len(data) == 0 {
		redisDirtyCorrupt.Store(true)
		markCorruptJournalPath(dirtyPath)
		batchLastErrVal.Store("corrupt empty dirty redis cache journal")
		isolateUntrustedRedisCache()
		recoverErr = fmt.Errorf("corrupt empty dirty redis cache journal %s", dirtyPath)
	} else {
		var payload redisDirtyCacheJournal
		if uErr := common.Unmarshal(data, &payload); uErr != nil {
			redisDirtyCorrupt.Store(true)
			markCorruptJournalPath(dirtyPath)
			batchLastErrVal.Store("corrupt dirty redis cache journal")
			isolateUntrustedRedisCache()
			recoverErr = fmt.Errorf("failed to parse dirty redis cache journal %s: %w", dirtyPath, uErr)
		} else {
			redisDirtyMu.Lock()
			for _, uid := range payload.Users {
				if uid > 0 {
					bumpUserCacheEpoch(uid)
					redisDirtyUsers[uid] = true
				}
			}
			for _, tid := range payload.Tokens {
				if tid > 0 {
					bumpTokenCacheEpoch(tid)
					redisDirtyTokens[tid] = true
					if key := payload.TokenCacheKeys[tid]; validTokenCacheKey(key) {
						redisDirtyTokenKeys[tid] = key
					}
				}
			}
			redisDirtyMu.Unlock()
		}
	}

	if mirrorErr := loadDirtyCacheMirror(); mirrorErr != nil {
		recoverErr = errors.Join(recoverErr, mirrorErr)
	}

	if flushErr := flushDirtyRedisCacheWithErr(); flushErr != nil && recoverErr == nil && !redisDirtyCorrupt.Load() {
		recoverErr = flushErr
	}
	return recoverErr
}

func markUserRedisDirty(userId int) {
	bumpUserCacheEpoch(userId)
	if userId <= 0 {
		return
	}
	redisDirtyMu.Lock()
	already := redisDirtyUsers[userId]
	redisDirtyUsers[userId] = true
	redisDirtyMu.Unlock()
	if !already {
		syncDirtyCacheEntity(batchItemKindUser, userId)
	}
}

func clearUserRedisDirty(userId int) {
	redisDirtyMu.Lock()
	if len(pendingCacheReplays[replayCacheTarget{batchItemKindUser, userId}]) != 0 {
		redisDirtyMu.Unlock()
		return
	}
	existed := redisDirtyUsers[userId]
	delete(redisDirtyUsers, userId)
	redisDirtyMu.Unlock()
	if existed {
		syncDirtyCacheEntity(batchItemKindUser, userId)
	}
}

func isUserRedisDirty(userId int) bool {
	if !ensureRedisCacheTrusted() {
		return true
	}
	redisDirtyMu.RLock()
	dirty := redisDirtyUsers[userId]
	redisDirtyMu.RUnlock()
	return dirty
}

func markTokenRedisDirty(tokenId int) {
	markTokenRedisDirtyWithKey(tokenId, "")
}

func markTokenRedisDirtyWithKey(tokenId int, rawKey string) {
	bumpTokenCacheEpoch(tokenId)
	if tokenId <= 0 {
		return
	}
	redisDirtyMu.Lock()
	already := redisDirtyTokens[tokenId]
	if rawKey != "" {
		key := "token:" + common.GenerateHMAC(normalizeRawTokenKey(rawKey))
		already = already && redisDirtyTokenKeys[tokenId] == key
		redisDirtyTokenKeys[tokenId] = key
	}
	redisDirtyTokens[tokenId] = true
	redisDirtyMu.Unlock()
	if !already {
		syncDirtyCacheEntity(batchItemKindToken, tokenId)
	}
}

func clearTokenRedisDirty(tokenId int) {
	redisDirtyMu.Lock()
	if len(pendingCacheReplays[replayCacheTarget{batchItemKindToken, tokenId}]) != 0 {
		redisDirtyMu.Unlock()
		return
	}
	existed := redisDirtyTokens[tokenId]
	delete(redisDirtyTokens, tokenId)
	delete(redisDirtyTokenKeys, tokenId)
	redisDirtyMu.Unlock()
	if existed {
		syncDirtyCacheEntity(batchItemKindToken, tokenId)
	}
}

func isTokenRedisDirty(tokenId int) bool {
	if !ensureRedisCacheTrusted() {
		return true
	}
	redisDirtyMu.RLock()
	dirty := redisDirtyTokens[tokenId]
	redisDirtyMu.RUnlock()
	return dirty
}

type BatchUpdateHealth struct {
	Enabled          bool   `json:"enabled"`
	Accepting        bool   `json:"accepting"`
	Running          bool   `json:"running"`
	PendingRecords   int    `json:"pending_records"`
	JournalPersisted bool   `json:"journal_persisted,omitempty"`
	JournalCorrupt   bool   `json:"journal_corrupt,omitempty"`
	HasError         bool   `json:"has_error"`
	LastError        string `json:"last_error,omitempty"`
	LastAttemptUnix  int64  `json:"last_attempt_unix"`
	LastSuccessUnix  int64  `json:"last_success_unix"`
	LastDurationMs   int64  `json:"last_duration_ms"`
	RequeueCount     int64  `json:"requeue_count"`
	PanicCount       int64  `json:"panic_count"`
}

var (
	batchUpdaterRunning        atomic.Bool
	batchUpdaterAccepting      atomic.Bool
	batchUpdaterShutDown       atomic.Bool
	batchJournalPersisted      atomic.Bool
	batchJournalCorrupt        atomic.Bool
	batchPendingSidecarCorrupt atomic.Bool
	batchLastErrVal            atomic.Value // string
	batchUpdaterStopMu         sync.Mutex
	batchUpdaterStopped        bool
	batchUpdaterStopCh         = make(chan struct{})
	batchUpdaterDone           chan struct{}
	batchLastAttemptUnix       atomic.Int64
	batchLastSuccessUnix       atomic.Int64
	batchLastDurationMs        atomic.Int64
	batchRequeueCount          atomic.Int64
	batchPanicCount            atomic.Int64
)

func init() {
	for i := 0; i < BatchUpdateTypeCount; i++ {
		batchUpdateStores = append(batchUpdateStores, make(map[int]int))
		batchUpdateLocks = append(batchUpdateLocks, sync.Mutex{})
	}
}

func shouldUseBatchQueue() bool {
	return common.BatchUpdateEnabled && !batchUpdaterShutDown.Load()
}

func getBatchJournalPath() string {
	if custom := os.Getenv("BATCH_UPDATE_JOURNAL_PATH"); custom != "" {
		return custom
	}
	if info, err := os.Stat("data"); err == nil && info.IsDir() {
		return filepath.Join("data", "batch_update_journal.json")
	}
	return filepath.Join(os.TempDir(), "new-api-batch-update", "batch_update_journal.json")
}

func batchFlushItemDigest(item batchFlushItem) string {
	if a := item.TaskAdjustment; a != nil {
		return fmt.Sprintf("%s:%d:%d:task:%d:%d", item.Kind, item.TargetId, item.QuotaDelta, a.ID, a.Target)
	}
	if item.Cancellation != nil {
		c := item.Cancellation
		return fmt.Sprintf("%s:%d:%d:%d:%d:%d:%x", item.Kind, item.TargetId, item.QuotaDelta, c.PreConsumed, c.TokenID, c.TokenAmount, sha256.Sum256([]byte(c.RequestID)))
	}
	return fmt.Sprintf("%s:%d:%d:%d:%d", item.Kind, item.TargetId, item.QuotaDelta, item.UsedDelta, item.RequestDelta)
}

// A zero-row update can also mean a rejected update or a concurrent write.
// Only a successful, unscoped lookup proving physical absence is terminal.
// The receipt and the reason for skipping are part of the caller's transaction.
func auditMissingBatchTarget(tx *gorm.DB, batchID, kind string, id int) error {
	var target any
	switch kind {
	case batchItemKindUser:
		target = &User{}
	case batchItemKindToken:
		target = &Token{}
	case batchItemKindChannel:
		target = &Channel{}
	case batchItemKindSubscription:
		target = &UserSubscription{}
	default:
		return errBatchTargetNotFound
	}
	db := tx.Session(&gorm.Session{NewDB: true})
	var row struct{ Id int }
	check := lockForUpdate(db.Unscoped().Model(target)).Select("id").Where("id = ?", id).Limit(1).Find(&row)
	if check.Error != nil {
		return check.Error
	}
	if check.RowsAffected != 0 {
		return fmt.Errorf("%w: batch_id=%s", errBatchTargetNotFound, batchID)
	}
	skipped := fmt.Sprintf("%s:%d", kind, id)
	if batchID != "" {
		result := db.Model(&BatchUpdateRecord{}).Where("batch_id = ?", batchID).UpdateColumn("skipped_target", skipped)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errBatchTargetNotFound
		}
	}
	common.SysError(fmt.Sprintf("billing target physically absent, skipping entry: batch=%s target=%s", batchID, skipped))
	return nil
}

func ensureBatchIdempotencyReady(db *gorm.DB) error {
	if db == nil {
		return errors.New("missing billing database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	if _, loaded := batchDBInitMap.Load(sqlDB); loaded {
		return nil
	}
	batchDBInitMu.Lock()
	defer batchDBInitMu.Unlock()
	if _, loaded := batchDBInitMap.Load(sqlDB); loaded {
		return nil
	}
	migrator := db.Migrator()
	for _, table := range []any{&User{}, &Token{}} {
		if !migrator.HasTable(table) || migrator.HasColumn(table, "BatchReserved") {
			continue
		}
		if err := migrator.AddColumn(table, "BatchReserved"); err != nil && !migrator.HasColumn(table, "BatchReserved") {
			return err
		}
	}
	if err := db.Session(&gorm.Session{NewDB: true}).AutoMigrate(&BatchUpdateRecord{}, &BatchDirtyCacheRecord{}, &BatchQuotaHold{}); err != nil {
		return err
	}
	_ = db.Callback().Update().After("gorm:begin_transaction").Before("gorm:before_update").Register("newapi:batch_capture_tx", func(tx *gorm.DB) {
		if holderVal, ok := tx.Get(batchSettingKeyTxHold); ok {
			if holder, ok := holderVal.(**gorm.DB); ok && holder != nil {
				*holder = tx
			}
		}
	})
	_ = db.Callback().Update().Before("gorm:update").Register("newapi:batch_idempotency", func(tx *gorm.DB) {
		if holderVal, ok := tx.Get(batchSettingKeyTxHold); ok {
			if holder, ok := holderVal.(**gorm.DB); ok && holder != nil {
				*holder = tx
			}
		}
		val, ok := tx.Get(batchSettingKeyID)
		if !ok {
			return
		}
		batchID, _ := val.(string)
		if batchID == "" || tx.Error != nil {
			return
		}
		expectedPayload := ""
		if pVal, hasP := tx.Get(batchSettingKeyPayload); hasP {
			expectedPayload, _ = pVal.(string)
		}
		inner := tx.Session(&gorm.Session{NewDB: true})
		var existingRecords []BatchUpdateRecord
		if err := inner.Model(&BatchUpdateRecord{}).Where("batch_id = ?", batchID).Limit(1).Find(&existingRecords).Error; err != nil {
			tx.AddError(err)
			return
		}
		if len(existingRecords) > 0 {
			rec := existingRecords[0]
			if rec.Payload == "" || rec.Payload != expectedPayload {
				tx.AddError(fmt.Errorf("%w: batch_id=%s committed=%s incoming=%s", errBatchPayloadConflict, batchID, rec.Payload, expectedPayload))
				return
			}
			tx.AddError(errBatchAlreadyCommitted)
			return
		}
		if err := inner.Create(&BatchUpdateRecord{
			BatchId:   batchID,
			Payload:   expectedPayload,
			CreatedAt: common.GetTimestamp(),
		}).Error; err != nil {
			tx.AddError(err)
		}
	})
	_ = db.Callback().Update().After("gorm:update").Before("gorm:commit_or_rollback_transaction").Register("newapi:batch_verify_rows", func(tx *gorm.DB) {
		val, ok := tx.Get(batchSettingKeyID)
		if !ok {
			return
		}
		batchID, _ := val.(string)
		if batchID == "" || tx.Error != nil {
			return
		}
		value, ok := tx.Get("newapi:batch_item")
		item, valid := value.(batchFlushItem)
		if !ok || !valid || item.BatchId != batchID {
			tx.AddError(errBatchPayloadConflict)
			return
		}
		if tx.Statement.RowsAffected == 0 {
			if err := auditMissingBatchTarget(tx, batchID, item.Kind, item.TargetId); err != nil {
				tx.AddError(err)
				return
			}
		}
		if err := releaseSharedQuotaHold(tx, item); err != nil {
			tx.AddError(err)
		}
	})
	batchDBInitMap.Store(sqlDB, true)
	return nil
}

func isBatchRecordCommitted(item batchFlushItem) bool {
	batchID := item.BatchId
	if DB == nil || batchID == "" {
		return false
	}
	var count int64
	err := DB.Session(&gorm.Session{NewDB: true}).Model(&BatchUpdateRecord{}).Where("batch_id = ? AND payload = ?", batchID, batchFlushItemDigest(item)).Count(&count).Error
	return err == nil && count > 0
}

// ResetBatchUpdaterForTest resets in-memory shutdown/dirty state and clears leftover test queues.
// It intentionally does not delete external journal files on disk; tests must isolate BATCH_UPDATE_JOURNAL_PATH.
func ResetBatchUpdaterForTest() {
	batchAdmission.Lock()
	defer batchAdmission.Unlock()
	sealQuotaJournal()
	quotaJournal.failed.Store(false)
	batchUpdaterShutDown.Store(false)
	batchJournalPersisted.Store(false)
	batchJournalCorrupt.Store(false)
	batchPendingSidecarCorrupt.Store(false)
	redisDirtyCorrupt.Store(false)
	redisAllCacheUntrusted.Store(false)
	redisMirrorReadFailed.Store(false)
	redisMirrorWriteFailed.Store(false)
	batchLastErrVal.Store("")
	for i := 0; i < BatchUpdateTypeCount; i++ {
		batchUpdateLocks[i].Lock()
		batchUpdateStores[i] = make(map[int]int)
		batchUpdateLocks[i].Unlock()
	}
	batchItemsMu.Lock()
	batchInFlightItems = nil
	pendingSharedQuota = nil
	batchItemsMu.Unlock()
	redisDirtyMu.Lock()
	redisDirtyUsers = make(map[int]bool)
	redisDirtyTokens = make(map[int]bool)
	redisDirtyTokenKeys = make(map[int]string)
	pendingCacheReplays = make(map[replayCacheTarget]map[string]struct{})
	redisDirtyMu.Unlock()
	inFlightHoldsMu.Lock()
	inFlightUserRedisHolds = make(map[int]int)
	inFlightTokenRedisHolds = make(map[int]int)
	inFlightHoldsMu.Unlock()
	corruptJournalsMu.Lock()
	corruptJournalPaths = make(map[string]bool)
	corruptJournalsMu.Unlock()
	userCacheEpochs = sync.Map{}
	tokenCacheEpochs = sync.Map{}
	common.ResetQuotaSequenceGeneration()
	userMutationSeqs = sync.Map{}
	tokenMutationSeqs = sync.Map{}
}

func InitBatchUpdater() error {
	batchUpdaterStopMu.Lock()
	if batchUpdaterStopped {
		batchUpdaterStopCh = make(chan struct{})
		batchUpdaterStopped = false
	}
	stopCh := batchUpdaterStopCh
	done := make(chan struct{})
	batchUpdaterDone = done
	batchUpdaterStopMu.Unlock()

	batchUpdaterShutDown.Store(false)
	batchUpdaterAccepting.Store(true)
	batchUpdaterRunning.Store(true)

	recoveryErr := RecoverBatchUpdateJournal()

	gopool.Go(func() {
		defer close(done)
		defer batchUpdaterRunning.Store(false)
		interval := common.BatchUpdateInterval
		if interval <= 0 {
			interval = 5
		}
		ticker := time.NewTicker(time.Duration(interval) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				batchUpdate()
				if redisMirrorReadFailed.Load() {
					_ = loadDirtyCacheMirror()
				}
				redisDirtyMu.RLock()
				dirty := len(redisDirtyUsers)+len(redisDirtyTokens) > 0
				redisDirtyMu.RUnlock()
				if common.RedisEnabled && dirty && common.RDB != nil && common.RDB.Ping(context.Background()).Err() == nil {
					if err := flushDirtyRedisCacheWithErr(); err != nil {
						common.SysError(err.Error())
					}
				}
				if err := settleExpiredQuotaHolds(common.GetTimestamp()); err != nil {
					batchLastErrVal.Store(err.Error())
					common.SysError("shared quota recovery failed: " + err.Error())
				}
			case <-stopCh:
				return
			}
		}
	})
	return recoveryErr
}

// FlushBatchUpdate immediately flushes all pending in-memory quota/usage deltas to DB.
func FlushBatchUpdate() {
	batchUpdate()
}

// ShutdownBatchUpdater stops accepting new batch items, waits for in-flight async refunds,
// flushes remaining records with bounded retries, and persists a durable recovery journal on outage.
func ShutdownBatchUpdater() {
	if err := ShutdownBatchUpdaterWithErr(); err != nil {
		common.SysError("batch updater shutdown incomplete, persisted to journal: " + err.Error())
	}
}

func ShutdownBatchUpdaterWithErr() error {
	batchUpdaterStopMu.Lock()
	if !batchUpdaterStopped {
		close(batchUpdaterStopCh)
		batchUpdaterStopped = true
	}
	done := batchUpdaterDone
	batchUpdaterStopMu.Unlock()
	if done != nil {
		<-done
	}

	// Direct refunds also leave durable sidecars when the database is down.
	if !common.BatchUpdateEnabled {
		if !common.WaitAsyncRefunds(5 * time.Second) {
			return errors.New("timed out waiting for direct quota refunds at shutdown")
		}
		if batchJournalPersisted.Load() {
			return RecoverBatchUpdateJournal()
		}
		return nil
	}
	// Wait for any in-flight async billing refunds before closing the batch queue.
	if !common.WaitAsyncRefunds(5 * time.Second) {
		common.SysError("timed out waiting for async billing refunds during shutdown; late refunds will write directly to DB")
	}

	batchAdmission.Lock()
	batchUpdaterShutDown.Store(true)
	batchUpdaterAccepting.Store(false)
	batchAdmission.Unlock()

	const maxShutdownFlushAttempts = 5
	for attempt := 0; attempt < maxShutdownFlushAttempts; attempt++ {
		if !hasAnyCorruptJournalPath() {
			enqueueUncommittedSidecarJournalsForShutdown()
		}
		batchUpdate()
		if GetBatchUpdateHealth().PendingRecords == 0 {
			dirtyErr := flushDirtyRedisCacheWithErr()
			primaryPath := getBatchJournalPath()
			uncommittedFiles := 0
			for _, candidate := range discoverBatchJournalFiles(primaryPath) {
				if !canSafelyDeleteJournalFile(candidate) {
					uncommittedFiles++
					continue
				}
				if rmErr := os.Remove(candidate); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return fmt.Errorf("flushed batch records but failed to remove journal %s: %w", candidate, rmErr)
				}
			}
			if dirtyErr != nil {
				return fmt.Errorf("failed to persist dirty redis cache state during shutdown: %w", dirtyErr)
			}
			if hasAnyCorruptJournalPath() || uncommittedFiles > 0 {
				return fmt.Errorf("unrecovered batch update journal preserved at %s", primaryPath)
			}
			batchJournalPersisted.Store(false)
			return nil
		}
		if attempt < maxShutdownFlushAttempts-1 {
			time.Sleep(time.Duration(15*(attempt+1)) * time.Millisecond)
		}
	}

	dirtyErr := flushDirtyRedisCacheWithErr()
	savedPath, err := saveBatchUpdateJournalPath()
	if err != nil {
		return fmt.Errorf("flush failed and journal save failed: %w", err)
	}
	if dirtyErr != nil {
		return fmt.Errorf("database unavailable during shutdown (%d records persisted to %s) and dirty cache save failed: %w",
			GetBatchUpdateHealth().PendingRecords, savedPath, dirtyErr)
	}
	return fmt.Errorf("database unavailable during shutdown; %d pending batch records persisted to %s",
		GetBatchUpdateHealth().PendingRecords, savedPath)
}

func validateBatchFlushItem(item batchFlushItem) error {
	if a := item.TaskAdjustment; a != nil {
		if a.ID <= 0 || a.Target <= 0 || a.Target >= common.MaxQuota || item.QuotaDelta <= 0 || item.QuotaDelta > common.MaxQuota-a.Target ||
			item.RefundGroup == "" || item.SharedQuota || item.Cancellation != nil || item.UsedDelta != 0 || item.RequestDelta != 0 ||
			(item.Kind != batchItemKindUser && item.Kind != batchItemKindSubscription) {
			return errors.New("invalid task refund adjustment")
		}
	}
	if strings.TrimSpace(item.BatchId) == "" {
		return errors.New("batch flush item has empty batch_id")
	}
	if item.TargetId <= 0 {
		return fmt.Errorf("batch flush item %s has invalid target_id %d", item.BatchId, item.TargetId)
	}
	if item.Kind == batchItemKindCancel {
		c := item.Cancellation
		if c == nil || item.RefundGroup == "" || strings.TrimSpace(c.RequestID) == "" ||
			c.PreConsumed <= 0 || c.PreConsumed > int64(item.QuotaDelta) || item.QuotaDelta > common.MaxQuota ||
			c.TokenAmount < 0 || c.TokenAmount > common.MaxQuota || (c.TokenAmount > 0 && c.TokenID <= 0) {
			return fmt.Errorf("invalid subscription cancellation %s", item.BatchId)
		}
	} else if item.Cancellation != nil {
		return errBatchPayloadConflict
	}
	if item.RefundGroup != "" && (item.BatchId != item.RefundGroup+"-"+item.Kind ||
		item.SharedQuota || item.QuotaDelta <= 0 || item.UsedDelta != 0 || item.RequestDelta != 0 ||
		(item.Kind != batchItemKindUser && item.Kind != batchItemKindToken && item.Kind != batchItemKindSubscription && item.Kind != batchItemKindCancel)) {
		return fmt.Errorf("invalid refund group for %s", item.BatchId)
	}
	switch item.Kind {
	case batchItemKindVoid:
		if !strings.HasPrefix(item.BatchId, "v-") || item.QuotaDelta <= 0 || item.UsedDelta != 0 || item.RequestDelta != 0 || item.SharedQuota {
			return fmt.Errorf("invalid shared quota reversal %s", item.BatchId)
		}
		return nil
	case batchItemKindSubscription, batchItemKindCancel:
		if item.QuotaDelta <= 0 || item.SharedQuota || item.UsedDelta != 0 || item.RequestDelta != 0 {
			return fmt.Errorf("invalid subscription refund %s", item.BatchId)
		}
		return nil
	case batchItemKindToken, batchItemKindChannel, batchItemKindUser:
		return nil
	default:
		return fmt.Errorf("batch flush item %s has unrecognized kind %q", item.BatchId, item.Kind)
	}
}

func sameBatchFlushItemPayload(a, b batchFlushItem) bool {
	return a.BatchId == b.BatchId &&
		a.Kind == b.Kind &&
		a.TargetId == b.TargetId &&
		a.QuotaDelta == b.QuotaDelta &&
		a.UsedDelta == b.UsedDelta &&
		a.RequestDelta == b.RequestDelta && a.SharedQuota == b.SharedQuota &&
		(a.TaskAdjustment == b.TaskAdjustment || (a.TaskAdjustment != nil && b.TaskAdjustment != nil && *a.TaskAdjustment == *b.TaskAdjustment)) &&
		(a.Cancellation == b.Cancellation || (a.Cancellation != nil && b.Cancellation != nil && *a.Cancellation == *b.Cancellation))
}

func discoverBatchJournalFiles(primaryPath string) []string {
	seen := make(map[string]struct{})
	var files []string
	addIfFile := func(p string) {
		if strings.HasSuffix(p, ".tmp") || strings.HasSuffix(p, ".quarantined") {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			seen[p] = struct{}{}
			files = append(files, p)
		}
	}
	addIfFile(primaryPath)
	addIfFile(primaryPath + ".pending")
	// ReadDir also works with literal brackets in the configured directory.
	dir, base := filepath.Dir(primaryPath), filepath.Base(primaryPath)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		batchLastErrVal.Store("cannot list quota journals")
		markCorruptJournalPath(dir)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, base+".pending.") && !strings.HasPrefix(name, base+".wal.") {
			continue
		}
		path := primaryPath + strings.TrimPrefix(name, base)
		if active := quotaJournal.activePath.Load(); active != nil && path == *active {
			continue
		}
		addIfFile(path)
	}
	return files
}

func canSafelyDeleteJournalFile(filePath string) bool {
	if isCorruptJournalPath(filePath) {
		return false
	}
	items, exists, err := loadAndValidateJournalFile(filePath)
	if err != nil {
		return false
	}
	if !exists || len(items) == 0 {
		return true
	}
	committedPayloads, qErr := queryCommittedBatchPayloads(items)
	if qErr != nil {
		return false
	}
	for _, it := range items {
		savedDigest, ok := committedPayloads[it.BatchId]
		if !ok {
			return false
		}
		if savedDigest != batchFlushItemDigest(it) {
			return false
		}
	}
	return true
}

func canOverwriteJournalPath(filePath string, snapshot []batchFlushItem) bool {
	if isCorruptJournalPath(filePath) {
		return false
	}
	if _, err := os.Stat(filePath); errors.Is(err, os.ErrNotExist) {
		return true
	}
	existingItems, exists, err := loadAndValidateJournalFile(filePath)
	if err != nil {
		return false
	}
	if !exists || len(existingItems) == 0 {
		return true
	}
	inSnapshot := make(map[string]batchFlushItem, len(snapshot))
	for _, it := range snapshot {
		inSnapshot[it.BatchId] = it
	}
	var notInSnapshot []batchFlushItem
	for _, it := range existingItems {
		if snapIt, ok := inSnapshot[it.BatchId]; ok {
			if !sameBatchFlushItemPayload(snapIt, it) {
				return false
			}
			continue
		}
		notInSnapshot = append(notInSnapshot, it)
	}
	if len(notInSnapshot) == 0 {
		return true
	}
	committedPayloads, qErr := queryCommittedBatchPayloads(notInSnapshot)
	if qErr != nil {
		return false
	}
	for _, it := range notInSnapshot {
		savedDigest, ok := committedPayloads[it.BatchId]
		if !ok {
			return false
		}
		if savedDigest != batchFlushItemDigest(it) {
			return false
		}
	}
	return true
}

func selectAvailableJournalWritePath(primaryPath string, snapshot []batchFlushItem) string {
	if !isCorruptJournalPath(primaryPath) && !batchJournalCorrupt.Load() && canOverwriteJournalPath(primaryPath, snapshot) {
		return primaryPath
	}
	sidecar := primaryPath + ".pending"
	if !isCorruptJournalPath(sidecar) && !batchPendingSidecarCorrupt.Load() && canOverwriteJournalPath(sidecar, snapshot) {
		return sidecar
	}
	for idx := 1; ; idx++ {
		cand := fmt.Sprintf("%s.pending.%d", primaryPath, idx)
		if isCorruptJournalPath(cand) {
			continue
		}
		if _, err := os.Stat(cand); err != nil {
			// Surface an inaccessible directory to the writer rather than looping forever.
			return cand
		}
	}
}

// SaveBatchUpdateJournal atomically writes all queued and in-flight batch items to disk
// with their stable BatchIds so they can be replayed idempotently on restart.
func SaveBatchUpdateJournal() error {
	_, err := saveBatchUpdateJournalPath()
	return err
}

func saveBatchUpdateJournalPath() (string, error) {
	batchUpdateExecMu.Lock()
	defer batchUpdateExecMu.Unlock()
	drainStoresIntoInFlight()

	batchItemsMu.Lock()
	snapshot := make([]batchFlushItem, len(batchInFlightItems))
	copy(snapshot, batchInFlightItems)
	batchItemsMu.Unlock()

	primaryPath := getBatchJournalPath()
	if len(snapshot) == 0 {
		if hasAnyCorruptJournalPath() || !canSafelyDeleteJournalFile(primaryPath) {
			return primaryPath, fmt.Errorf("unrecovered batch update journal preserved at %s", primaryPath)
		}
		if rmErr := os.Remove(primaryPath); rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
			batchJournalPersisted.Store(false)
			return primaryPath, nil
		} else {
			return primaryPath, rmErr
		}
	}

	journalPath := selectAvailableJournalWritePath(primaryPath, snapshot)
	if err := writeBatchJournal(journalPath, snapshot); err != nil {
		return journalPath, err
	}
	batchJournalPersisted.Store(true)
	return journalPath, nil
}

func writeBatchJournal(path string, items []batchFlushItem) error {
	data, err := common.Marshal(items)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func loadAndValidateJournalFile(filePath string) ([]batchFlushItem, bool, error) {
	if isQuotaJournal(filePath) {
		items, err := readQuotaJournal(filePath)
		return items, true, err
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, true, err
	}
	var items []batchFlushItem
	if err := common.Unmarshal(data, &items); err != nil {
		return nil, true, fmt.Errorf("failed to parse batch update journal %s: %w", filePath, err)
	}
	// Older standalone refund files already encode the common receipt prefix.
	group, refundFile := strings.CutPrefix(filePath, getBatchJournalPath()+".pending.refund-")
	for i := range items {
		it := &items[i]
		if refundFile && it.RefundGroup == "" && it.BatchId == group+"-"+it.Kind {
			it.RefundGroup = group
		}
		if vErr := validateBatchFlushItem(*it); vErr != nil {
			return nil, true, fmt.Errorf("invalid entry in batch update journal %s: %w", filePath, vErr)
		}
	}
	return items, true, nil
}

func invalidateReplayedCacheEntities(items []batchFlushItem) {
	for _, it := range items {
		if it.Cancellation != nil && it.Cancellation.TokenAmount > 0 {
			it.Kind, it.TargetId = batchItemKindToken, it.Cancellation.TokenID
		}
		switch it.Kind {
		case batchItemKindUser:
			markUserRedisDirty(it.TargetId)
			if common.RedisEnabled {
				if delErr := invalidateUserCache(it.TargetId); delErr == nil {
					clearUserRedisDirty(it.TargetId)
				}
			}
		case batchItemKindToken:
			markTokenRedisDirty(it.TargetId)
			if common.RedisEnabled {
				retryTokenCacheInvalidation(it.TargetId)
			}
		}
	}
}

// HasBlockingBatchRecovery keeps stale debits out of direct-mode service.
// Independent refund, usage and reversal files can finish on the retry worker.
func HasBlockingBatchRecovery() bool {
	if GetBatchUpdateHealth().PendingRecords > 0 {
		return true
	}
	for _, path := range discoverBatchJournalFiles(getBatchJournalPath()) {
		if !isSettlementJournal(path) {
			return true
		}
	}
	return false
}

// RecoverBatchUpdateJournal reloads all persisted primary and sidecar batch journals
// from disk, validates entries, detects conflicting duplicates (including against persisted DB receipts),
// invalidates stale Redis keys, and flushes all valid non-conflicting items idempotently.
func RecoverBatchUpdateJournal() error {
	primaryPath := getBatchJournalPath()
	sidecarPath := primaryPath + ".pending"

	batchJournalCorrupt.Store(false)
	batchPendingSidecarCorrupt.Store(false)
	redisDirtyCorrupt.Store(false)
	corruptJournalsMu.Lock()
	corruptJournalPaths = make(map[string]bool)
	corruptJournalsMu.Unlock()

	var errs []string
	if dirtyErr := RecoverDirtyRedisCache(); dirtyErr != nil {
		errs = append(errs, dirtyErr.Error())
	}

	candidates := discoverBatchJournalFiles(primaryPath)
	if len(candidates) == 0 {
		if err := settleExpiredQuotaHolds(common.GetTimestamp()); err != nil {
			errs = append(errs, err.Error())
		}
		batchJournalPersisted.Store(false)
		if len(errs) > 0 {
			return errors.New(strings.Join(errs, "; "))
		}
		return nil
	}

	type parsedJournal struct {
		path  string
		items []batchFlushItem
	}

	var validJournals []parsedJournal
	var allItems []batchFlushItem
	seenByID := make(map[string]batchFlushItem)
	originByID := make(map[string]string)
	conflictIDs := make(map[string]bool)

	flagCorruptPath := func(fp string) {
		markCorruptJournalPath(fp)
		if fp == primaryPath {
			batchJournalCorrupt.Store(true)
		} else if fp == sidecarPath {
			batchPendingSidecarCorrupt.Store(true)
		} else {
			batchPendingSidecarCorrupt.Store(true)
		}
	}

	for _, fp := range candidates {
		items, exists, err := loadAndValidateJournalFile(fp)
		if err != nil {
			flagCorruptPath(fp)
			batchLastErrVal.Store("corrupt batch update journal")
			errs = append(errs, err.Error())
			// A torn final append does not invalidate earlier complete, checksummed entries.
			if len(items) == 0 {
				continue
			}
		}
		if !exists {
			continue
		}
		if len(items) == 0 {
			_ = os.Remove(fp)
			continue
		}
		validJournals = append(validJournals, parsedJournal{path: fp, items: items})
		allItems = append(allItems, items...)
		for _, it := range items {
			if prev, dup := seenByID[it.BatchId]; dup {
				if !sameBatchFlushItemPayload(prev, it) {
					conflictIDs[it.BatchId] = true
					flagCorruptPath(originByID[it.BatchId])
					flagCorruptPath(fp)
					batchLastErrVal.Store("conflicting batch update journal entries")
					errs = append(errs, fmt.Sprintf("conflicting journal entries for batch_id %s between %s and %s",
						it.BatchId, originByID[it.BatchId], fp))
				}
				continue
			}
			seenByID[it.BatchId] = it
			originByID[it.BatchId] = fp
		}
	}

	if len(allItems) > 0 {
		if committedPayloads, qErr := queryCommittedBatchPayloads(allItems); qErr == nil {
			for _, pj := range validJournals {
				for _, it := range pj.items {
					if savedDigest, ok := committedPayloads[it.BatchId]; ok && savedDigest != batchFlushItemDigest(it) {
						conflictIDs[it.BatchId] = true
						flagCorruptPath(pj.path)
						batchLastErrVal.Store("conflicting batch update journal receipt")
						errs = append(errs, fmt.Sprintf("journal entry batch_id %s in %s conflicts with previously committed receipt (%s != %s)",
							it.BatchId, pj.path, batchFlushItemDigest(it), savedDigest))
					}
				}
			}
		}
	}

	// Conflicting evidence on either side blocks the whole refund. Otherwise
	// replay could credit just the wallet, or just the token, on each restart.
	if len(conflictIDs) > 0 {
		blockedGroups := make(map[string]bool)
		for _, item := range allItems {
			if item.RefundGroup != "" && conflictIDs[item.BatchId] {
				blockedGroups[item.RefundGroup] = true
			}
		}
		for _, pj := range validJournals {
			for _, item := range pj.items {
				if blockedGroups[item.RefundGroup] {
					conflictIDs[item.BatchId] = true
					flagCorruptPath(pj.path)
				}
			}
		}
	}

	var merged []batchFlushItem
	directSettlement := false
	addedByID := make(map[string]bool)
	for _, pj := range validJournals {
		// Direct-mode settlement files can be retried online. They must not
		// become spendable balance or block startup like unapplied debits.
		if !common.BatchUpdateEnabled && isSettlementJournal(pj.path) {
			directSettlement = true
			continue
		}
		for _, it := range pj.items {
			if conflictIDs[it.BatchId] || addedByID[it.BatchId] {
				continue
			}
			addedByID[it.BatchId] = true
			merged = append(merged, it)
		}
	}

	if len(merged) > 0 || directSettlement {
		batchJournalPersisted.Store(true)
		batchItemsMu.Lock()
		existingIDs := make(map[string]struct{}, len(batchInFlightItems)+len(merged))
		for _, it := range batchInFlightItems {
			existingIDs[it.BatchId] = struct{}{}
		}
		redisDirtyMu.Lock()
		for _, it := range merged {
			if it.Kind == batchItemKindUser || it.Kind == batchItemKindToken {
				target := replayCacheTarget{it.Kind, it.TargetId}
				if pendingCacheReplays[target] == nil {
					pendingCacheReplays[target] = make(map[string]struct{})
				}
				pendingCacheReplays[target][it.BatchId] = struct{}{}
			}
			if _, dup := existingIDs[it.BatchId]; !dup {
				existingIDs[it.BatchId] = struct{}{}
				batchInFlightItems = append(batchInFlightItems, it)
			}
		}
		redisDirtyMu.Unlock()
		batchItemsMu.Unlock()

		for _, it := range merged {
			switch it.Kind {
			case batchItemKindUser:
				markUserRedisDirty(it.TargetId)
			case batchItemKindToken:
				markTokenRedisDirty(it.TargetId)
			}
		}
		batchUpdate()

		if pending := GetBatchUpdateHealth().PendingRecords; pending > 0 {
			errs = append(errs, fmt.Sprintf("batch update journal replay incomplete: %d records still pending", pending))
		} else {
			for _, pj := range validJournals {
				if !canSafelyDeleteJournalFile(pj.path) {
					if isSettlementJournal(pj.path) && !isCorruptJournalPath(pj.path) {
						batchJournalPersisted.Store(true)
						errs = append(errs, fmt.Sprintf("settlement journal pending retry: %s", pj.path))
					}
					continue
				}
				if rmErr := os.Remove(pj.path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					errs = append(errs, fmt.Sprintf("failed to remove replayed journal %s: %v", pj.path, rmErr))
				}
			}
			if len(errs) == 0 && !hasAnyCorruptJournalPath() {
				batchJournalPersisted.Store(false)
			}
		}
	} else if len(errs) == 0 && !hasAnyCorruptJournalPath() {
		batchJournalPersisted.Store(false)
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func GetBatchUpdateHealth() BatchUpdateHealth {
	for i := 0; i < BatchUpdateTypeCount; i++ {
		batchUpdateLocks[i].Lock()
	}
	batchItemsMu.Lock()

	pending := 0
	for i := 0; i < BatchUpdateTypeCount; i++ {
		for _, v := range batchUpdateStores[i] {
			if v != 0 {
				pending++
			}
		}
	}
	pending += len(batchInFlightItems) + len(pendingSharedQuota)

	batchItemsMu.Unlock()
	for i := BatchUpdateTypeCount - 1; i >= 0; i-- {
		batchUpdateLocks[i].Unlock()
	}

	lastErr, _ := batchLastErrVal.Load().(string)
	corrupt := hasAnyCorruptJournalPath()
	return BatchUpdateHealth{
		Enabled:          common.BatchUpdateEnabled,
		Accepting:        shouldUseBatchQueue() && batchUpdaterAccepting.Load(),
		Running:          common.BatchUpdateEnabled && batchUpdaterRunning.Load(),
		PendingRecords:   pending,
		JournalPersisted: batchJournalPersisted.Load() || quotaJournal.activePath.Load() != nil,
		JournalCorrupt:   corrupt,
		HasError:         lastErr != "" || quotaJournal.failed.Load() || corrupt || redisMirrorReadFailed.Load() || redisMirrorWriteFailed.Load() || redisAllCacheUntrusted.Load(),
		LastError:        lastErr,
		LastAttemptUnix:  batchLastAttemptUnix.Load(),
		LastSuccessUnix:  batchLastSuccessUnix.Load(),
		LastDurationMs:   batchLastDurationMs.Load(),
		RequeueCount:     batchRequeueCount.Load(),
		PanicCount:       batchPanicCount.Load(),
	}
}

// GetPublicBatchUpdateHealth strips raw database/driver error strings for unauthenticated /api/status responses.
func GetPublicBatchUpdateHealth() BatchUpdateHealth {
	h := GetBatchUpdateHealth()
	h.LastError = ""
	return h
}

func snapshotPendingAndInFlight(type_ int, id int) (int, []batchFlushItem) {
	if type_ < 0 || type_ >= BatchUpdateTypeCount {
		return 0, nil
	}
	batchUpdateLocks[type_].Lock()
	batchItemsMu.Lock()

	queued := batchUpdateStores[type_][id]
	var inFlight []batchFlushItem
	for i := range batchInFlightItems {
		it := batchInFlightItems[i]
		if it.TargetId != id {
			continue
		}
		match := false
		switch type_ {
		case BatchUpdateTypeUserQuota:
			match = it.Kind == batchItemKindUser && it.QuotaDelta != 0
		case BatchUpdateTypeUsedQuota:
			match = it.Kind == batchItemKindUser && it.UsedDelta != 0
		case BatchUpdateTypeRequestCount:
			match = it.Kind == batchItemKindUser && it.RequestDelta != 0
		case BatchUpdateTypeTokenQuota:
			match = it.Kind == batchItemKindToken && it.QuotaDelta != 0
		case BatchUpdateTypeChannelUsedQuota:
			match = it.Kind == batchItemKindChannel && it.QuotaDelta != 0
		}
		if match {
			inFlight = append(inFlight, it)
		}
	}

	batchItemsMu.Unlock()
	batchUpdateLocks[type_].Unlock()
	return queued, inFlight
}

// After admission closes, SQL can still show the balance before the final
// batch. Fail closed for new holds on that account until its debit is settled.
// Refunds and already authorized adjustments may still write through.
func hasUnflushedDebitOnShutdown(kind, id int) bool {
	if !batchUpdaterShutDown.Load() {
		return false
	}
	queued, inFlight := snapshotPendingAndInFlight(kind, id)
	if queued < 0 {
		return true
	}
	for _, item := range inFlight {
		if item.QuotaDelta < 0 {
			return true
		}
	}
	return false
}

func queryCommittedBatchPayloads(items []batchFlushItem) (map[string]string, error) {
	if DB == nil || len(items) == 0 {
		return nil, nil
	}
	if err := ensureBatchIdempotencyReady(DB); err != nil {
		return nil, err
	}
	return batchReceiptPayloads(DB, items)
}

func batchReceiptPayloads(db *gorm.DB, items []batchFlushItem) (map[string]string, error) {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		if it.BatchId != "" {
			ids = append(ids, it.BatchId)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	out := make(map[string]string)
	// Bound the number of parameters for large restart batches on all supported databases.
	for len(ids) > 0 {
		n := min(len(ids), 500)
		var committed []BatchUpdateRecord
		err := db.Session(&gorm.Session{NewDB: true}).Model(&BatchUpdateRecord{}).
			Where("batch_id IN ?", ids[:n]).Find(&committed).Error
		if err != nil {
			return nil, fmt.Errorf("failed to verify in-flight batch receipts: %w", err)
		}
		for _, rec := range committed {
			out[rec.BatchId] = rec.Payload
		}
		ids = ids[n:]
	}
	return out, nil
}

func queryCommittedBatchIDSet(items []batchFlushItem) (map[string]struct{}, error) {
	payloads, err := queryCommittedBatchPayloads(items)
	if err != nil {
		return nil, err
	}
	return verifiedBatchIDSet(items, payloads)
}

func verifiedBatchIDSet(items []batchFlushItem, payloads map[string]string) (map[string]struct{}, error) {
	if len(payloads) == 0 {
		return nil, nil
	}
	out := make(map[string]struct{}, len(payloads))
	for _, item := range items {
		if payload, ok := payloads[item.BatchId]; ok {
			if payload != batchFlushItemDigest(item) {
				return nil, fmt.Errorf("%w: %s", errBatchPayloadConflict, item.BatchId)
			}
			out[item.BatchId] = struct{}{}
		}
	}
	return out, nil
}

func sameInFlightItems(a, b []batchFlushItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].BatchId != b[i].BatchId ||
			a[i].QuotaDelta != b[i].QuotaDelta ||
			a[i].UsedDelta != b[i].UsedDelta ||
			a[i].RequestDelta != b[i].RequestDelta {
			return false
		}
	}
	return true
}

func sameCommittedSet(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func sumUncommittedInFlightDelta(type_ int, items []batchFlushItem, committed map[string]struct{}) int {
	total := 0
	var seen map[string]struct{}
	for _, it := range items {
		if _, done := committed[it.BatchId]; done || it.SharedQuota {
			continue
		}
		if it.BatchId != "" {
			if seen == nil {
				seen = make(map[string]struct{}, len(items))
			}
			if _, dup := seen[it.BatchId]; dup {
				continue
			}
			seen[it.BatchId] = struct{}{}
		}
		switch type_ {
		case BatchUpdateTypeUserQuota, BatchUpdateTypeTokenQuota, BatchUpdateTypeChannelUsedQuota:
			total += it.QuotaDelta
		case BatchUpdateTypeUsedQuota:
			total += it.UsedDelta
		case BatchUpdateTypeRequestCount:
			total += it.RequestDelta
		}
	}
	return total
}

// The caller holds the account row lock and serializes local reservations.
// Read receipts on that transaction so a batch already included in the locked
// balance is never added a second time, even before its queue entry is removed.
func settlementAvailableQuota(tx *gorm.DB, kind, id, quota int, reserved int64) (int64, error) {
	available := int64(quota) - reserved
	if common.RedisEnabled || !common.BatchUpdateEnabled {
		return available, nil
	}
	queued, items := snapshotPendingAndInFlight(kind, id)
	available += int64(queued)
	if len(items) == 0 {
		return available, nil
	}
	payloads, err := batchReceiptPayloads(tx, items)
	if err != nil {
		return 0, err
	}
	committed, err := verifiedBatchIDSet(items, payloads)
	if err != nil {
		return 0, err
	}
	return available + int64(sumUncommittedInFlightDelta(kind, items, committed)), nil
}

// getPendingBatchDelta returns queued plus uncommitted in-flight deltas for id.
func getPendingBatchDelta(type_ int, id int) int {
	queued, inFlight := snapshotPendingAndInFlight(type_, id)
	if len(inFlight) == 0 {
		return queued
	}
	committed, err := queryCommittedBatchIDSet(inFlight)
	if err != nil {
		return queued
	}
	return queued + sumUncommittedInFlightDelta(type_, inFlight, committed)
}

// readConsistentUserQuotaSnapshot reads DB quota and uncommitted batch deltas atomically,
// excluding any in-flight item whose BatchUpdateRecord receipt has already committed in DB.
func readConsistentUserQuotaSnapshot(userId int) (int, error) {
	return readConsistentUserQuotaSnapshotInternal(userId, false)
}

func readConsistentUserQuotaSnapshotForReserve(userId int) (int, error) {
	return readConsistentUserQuotaSnapshotInternal(userId, true)
}

func readConsistentUserQuotaSnapshotInternal(userId int, includeRedisHold bool) (int, error) {
	for {
		seqBefore := currentUserMutationSeq(userId)
		if seqBefore%2 == 1 {
			lockDirectMutationShard(userId).Unlock()
			continue
		}
		batchUpdateLocks[BatchUpdateTypeUserQuota].Lock()
		holdBefore := 0
		if includeRedisHold {
			holdBefore = getUserInFlightRedisHold(userId)
		}
		batchUpdateLocks[BatchUpdateTypeUserQuota].Unlock()

		queuedBefore, inFlightBefore := snapshotPendingAndInFlight(BatchUpdateTypeUserQuota, userId)
		committedBefore, err := queryCommittedBatchIDSet(inFlightBefore)
		if err != nil {
			return 0, err
		}
		var balance struct {
			Quota         int
			BatchReserved int64
		}
		result := DB.Model(&User{}).Where("id = ?", userId).Select("quota", "batch_reserved").Find(&balance)
		dbQuota := balance.Quota
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected == 0 {
			return 0, gorm.ErrRecordNotFound
		}
		batchUpdateLocks[BatchUpdateTypeUserQuota].Lock()
		holdAfter := 0
		if includeRedisHold {
			holdAfter = getUserInFlightRedisHold(userId)
		}
		batchUpdateLocks[BatchUpdateTypeUserQuota].Unlock()

		queuedAfter, inFlightAfter := snapshotPendingAndInFlight(BatchUpdateTypeUserQuota, userId)
		if holdBefore != holdAfter || queuedBefore != queuedAfter || !sameInFlightItems(inFlightBefore, inFlightAfter) {
			continue
		}
		committedAfter, err := queryCommittedBatchIDSet(inFlightAfter)
		if err != nil {
			return 0, err
		}
		if !sameCommittedSet(committedBefore, committedAfter) || seqBefore != currentUserMutationSeq(userId) {
			continue
		}
		delta := queuedAfter + sumUncommittedInFlightDelta(BatchUpdateTypeUserQuota, inFlightAfter, committedAfter)
		return dbQuota + availableQuotaDelta(balance.BatchReserved, delta, holdAfter), nil
	}
}

// readConsistentUserBaseSnapshot reads full user cache fields with linearizable quota balance and mutation sequence.
func readConsistentUserBaseSnapshot(userId int) (*UserBase, uint64, error) {
	for {
		seqBefore := currentUserMutationSeq(userId)
		if seqBefore%2 == 1 {
			// Block on the active writer instead of spinning during a database call.
			lockDirectMutationShard(userId).Unlock()
			continue
		}
		queuedBefore, inFlightBefore := snapshotPendingAndInFlight(BatchUpdateTypeUserQuota, userId)
		committedBefore, err := queryCommittedBatchIDSet(inFlightBefore)
		if err != nil {
			return nil, 0, err
		}
		var user User
		if err := DB.Omit("password", "access_token").First(&user, "id = ?", userId).Error; err != nil {
			return nil, 0, err
		}
		queuedAfter, inFlightAfter := snapshotPendingAndInFlight(BatchUpdateTypeUserQuota, userId)
		if queuedBefore != queuedAfter || !sameInFlightItems(inFlightBefore, inFlightAfter) {
			continue
		}
		committedAfter, err := queryCommittedBatchIDSet(inFlightAfter)
		if err != nil {
			return nil, 0, err
		}
		if !sameCommittedSet(committedBefore, committedAfter) {
			continue
		}
		seqAfter := currentUserMutationSeq(userId)
		if seqBefore != seqAfter || seqAfter%2 == 1 {
			continue
		}
		base := user.ToBaseUser()
		delta := queuedAfter + sumUncommittedInFlightDelta(BatchUpdateTypeUserQuota, inFlightAfter, committedAfter)
		base.Quota += availableQuotaDelta(user.BatchReserved, delta, 0)
		return base, seqAfter, nil
	}
}

// readConsistentTokenSnapshot reads full DB token identity, linearizable remaining quota, and mutation sequence.
func readConsistentTokenSnapshot(tokenId int) (Token, int, uint64, error) {
	return readConsistentTokenSnapshotInternal(tokenId, false)
}

func readConsistentTokenSnapshotForReserve(tokenId int) (Token, int, uint64, error) {
	return readConsistentTokenSnapshotInternal(tokenId, true)
}

func readConsistentTokenSnapshotInternal(tokenId int, includeRedisHold bool) (Token, int, uint64, error) {
	for {
		seqBefore := currentTokenMutationSeq(tokenId)
		if seqBefore%2 == 1 {
			// Block on the active writer instead of spinning during a database call.
			lockDirectMutationShard(tokenId).Unlock()
			continue
		}
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		holdBefore := 0
		if includeRedisHold {
			holdBefore = getTokenInFlightRedisHold(tokenId)
		}
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()

		queuedBefore, inFlightBefore := snapshotPendingAndInFlight(BatchUpdateTypeTokenQuota, tokenId)
		committedBefore, err := queryCommittedBatchIDSet(inFlightBefore)
		if err != nil {
			return Token{}, 0, 0, err
		}
		var dbToken Token
		if err := DB.Where("id = ?", tokenId).First(&dbToken).Error; err != nil {
			return Token{}, 0, 0, err
		}
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		holdAfter := 0
		if includeRedisHold {
			holdAfter = getTokenInFlightRedisHold(tokenId)
		}
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()

		queuedAfter, inFlightAfter := snapshotPendingAndInFlight(BatchUpdateTypeTokenQuota, tokenId)
		if holdBefore != holdAfter || queuedBefore != queuedAfter || !sameInFlightItems(inFlightBefore, inFlightAfter) {
			continue
		}
		committedAfter, err := queryCommittedBatchIDSet(inFlightAfter)
		if err != nil {
			return Token{}, 0, 0, err
		}
		if !sameCommittedSet(committedBefore, committedAfter) {
			continue
		}
		seqAfter := currentTokenMutationSeq(tokenId)
		if seqBefore != seqAfter || seqAfter%2 == 1 {
			continue
		}
		uncommitted := queuedAfter + sumUncommittedInFlightDelta(BatchUpdateTypeTokenQuota, inFlightAfter, committedAfter)
		uncommitted = availableQuotaDelta(dbToken.BatchReserved, uncommitted, holdAfter)
		available := dbToken.RemainQuota + uncommitted
		dbToken.RemainQuota = available
		dbToken.UsedQuota -= uncommitted
		return dbToken, available, seqAfter, nil
	}
}

// Pin the counters themselves, not the process maps that own them. A dirty
// mark also advances the epoch, including when it has already been cleared.
func quotaSnapshotGuard(id int, token bool, epoch, seq uint64) func() bool {
	epochs, seqs := &userCacheEpochs, &userMutationSeqs
	if token {
		epochs, seqs = &tokenCacheEpochs, &tokenMutationSeqs
	}
	currentEpoch := getOrInitCacheEpochCounter(epochs, id)
	currentSeq := getOrInitSeqCounter(seqs, id)
	return func() bool {
		// A Lua request awaiting a reply can still turn out to be a miss.
		// Account for it on admission, but never publish it as a settled debit.
		if (token && getTokenInFlightRedisHold(id) != 0) || (!token && getUserInFlightRedisHold(id) != 0) {
			return false
		}
		if redisAllCacheUntrusted.Load() || currentEpoch.Load() != epoch || currentSeq.Load() != seq {
			return false
		}
		redisDirtyMu.RLock()
		defer redisDirtyMu.RUnlock()
		if token {
			return !redisDirtyTokens[id]
		}
		return !redisDirtyUsers[id]
	}
}

func readConsistentTokenByKeySnapshot(key string) (*Token, error) {
	var first Token
	if err := DB.Select("id").Where(commonKeyCol+" = ?", key).First(&first).Error; err != nil {
		return nil, err
	}
	return readTokenForCache(first.Id, key)
}

func readTokenForCache(id int, key string) (*Token, error) {
	var fill *common.QuotaCacheFill
	if common.RedisEnabled && !isTokenRedisDirty(id) {
		fill = common.BeginQuotaCacheFill("token:" + common.GenerateHMAC(key))
	}
	epoch := currentTokenCacheEpoch(id)
	token, _, seq, err := readConsistentTokenSnapshot(id)
	if err != nil {
		return nil, err
	}
	if token.Key != key {
		return nil, gorm.ErrRecordNotFound
	}
	if fill != nil && !isTokenRedisDirty(token.Id) {
		clearInvalidTokenNegativeCache(key)
		snapshot := token
		snapshot.Clean()
		fill.Queue(&snapshot, epoch, seq, quotaSnapshotGuard(token.Id, true, epoch, seq), "RemainQuota", "UsedQuota")
	}
	return &token, nil
}

func addNewRecord(type_ int, id int, value int) {
	if value == 0 || type_ < 0 || type_ >= BatchUpdateTypeCount {
		return
	}
	batchUpdateLocks[type_].Lock()
	defer batchUpdateLocks[type_].Unlock()
	batchUpdateStores[type_][id] += value
	if batchUpdateStores[type_][id] == 0 {
		delete(batchUpdateStores[type_], id)
	}
}

// tryAddBatchRecord atomically checks that batch admission is still open under the store lock.
// Returns false once ShutdownBatchUpdaterWithErr has closed admission so callers fall back to direct DB writes.
func tryAddBatchRecord(type_ int, id int, value int) bool {
	ok, _, _ := tryAddBatchRecordWithSeq(type_, id, value)
	return ok
}

func tryAddBatchRecordWithSeq(kind, id, value int) (bool, uint64, error) {
	queued, seq, err := enqueueQuotaDelta(kind, id, value)
	// Only a private queue failure can safely fall back to a direct change.
	if !common.RedisEnabled {
		err = nil
	}
	return queued, seq, err
}

func hasLocalPendingOrInFlight(type_ int, id int) bool {
	queued, inFlight := snapshotPendingAndInFlight(type_, id)
	return queued != 0 || len(inFlight) > 0
}

func enqueueUncommittedSidecarJournalsForShutdown() {
	primaryPath := getBatchJournalPath()
	candidates := discoverBatchJournalFiles(primaryPath)
	if len(candidates) == 0 {
		return
	}
	var toMerge []batchFlushItem
	for _, fp := range candidates {
		if isCorruptJournalPath(fp) {
			return
		}
		items, exists, err := loadAndValidateJournalFile(fp)
		if err != nil {
			return
		}
		if !exists || len(items) == 0 {
			continue
		}
		committed, qErr := queryCommittedBatchPayloads(items)
		if qErr != nil {
			return
		}
		for _, it := range items {
			if digest, ok := committed[it.BatchId]; ok {
				if digest != batchFlushItemDigest(it) {
					return
				}
				continue
			}
			toMerge = append(toMerge, it)
		}
	}
	if len(toMerge) == 0 {
		return
	}
	batchItemsMu.Lock()
	defer batchItemsMu.Unlock()
	existing := make(map[string]batchFlushItem, len(batchInFlightItems)+len(toMerge))
	for _, it := range batchInFlightItems {
		existing[it.BatchId] = it
	}
	pending := toMerge[:0]
	for _, it := range toMerge {
		if prev, dup := existing[it.BatchId]; dup {
			if !sameBatchFlushItemPayload(prev, it) {
				return
			}
			continue
		}
		existing[it.BatchId] = it
		pending = append(pending, it)
	}
	if len(pending) > 0 {
		batchInFlightItems = append(batchInFlightItems, pending...)
		batchJournalPersisted.Store(true)
	}
}

func enqueueQuotaDelta(kind, id, value int) (bool, uint64, error) {
	return enqueueQuotaDeltaReleasingHold(kind, id, value, 0, nil)
}

func enqueueQuotaDeltaReleasingHold(kind, id, value, holdToRelease int, minAfter *int) (bool, uint64, error) {
	if !shouldUseBatchQueue() {
		return false, 0, nil
	}
	batchAdmission.RLock()
	defer batchAdmission.RUnlock()
	if !shouldUseBatchQueue() {
		return false, 0, nil
	}
	if value == 0 {
		if holdToRelease > 0 {
			if kind == BatchUpdateTypeUserQuota {
				releaseUserInFlightRedisHold(id, holdToRelease)
			} else if kind == BatchUpdateTypeTokenQuota {
				releaseTokenInFlightRedisHold(id, holdToRelease)
			}
		}
		return true, 0, nil
	}
	if common.RedisEnabled && (kind == BatchUpdateTypeUserQuota || kind == BatchUpdateTypeTokenQuota) {
		entity, counters := batchItemKindUser, &userMutationSeqs
		if kind == BatchUpdateTypeTokenQuota {
			entity, counters = batchItemKindToken, &tokenMutationSeqs
		}
		item := batchFlushItem{Kind: entity, TargetId: id, BatchId: quotaJournalID(common.GetUUID(), entity, id), QuotaDelta: value, SharedQuota: true}
		// Sync the reference before starting the transaction. An uncommitted
		// reference has neither a hold nor a receipt and replays as zero.
		if err := appendQuotaJournalEntry(kind, id, value, item.BatchId); err != nil {
			return false, 0, err
		}
		seq, err := runDirectQuotaMutation(counters, id, func() error {
			if err := recordSharedQuotaDelta(item, minAfter); err != nil {
				return err
			}
			batchItemsMu.Lock()
			pendingSharedQuota = append(pendingSharedQuota, item)
			batchItemsMu.Unlock()
			if holdToRelease > 0 {
				if kind == BatchUpdateTypeUserQuota {
					releaseUserInFlightRedisHold(id, holdToRelease)
				} else {
					releaseTokenInFlightRedisHold(id, holdToRelease)
				}
			}
			return nil
		})
		return err == nil, seq, err
	}
	if err := appendQuotaJournal(kind, id, value); err != nil {
		return false, 0, err
	}
	batchUpdateLocks[kind].Lock()
	defer batchUpdateLocks[kind].Unlock()
	batchUpdateStores[kind][id] += value
	if batchUpdateStores[kind][id] == 0 {
		delete(batchUpdateStores[kind], id)
	}
	if holdToRelease > 0 {
		if kind == BatchUpdateTypeUserQuota {
			releaseUserInFlightRedisHold(id, holdToRelease)
		} else if kind == BatchUpdateTypeTokenQuota {
			releaseTokenInFlightRedisHold(id, holdToRelease)
		}
	}
	var seq uint64
	switch kind {
	case BatchUpdateTypeUserQuota:
		seq = getOrInitSeqCounter(&userMutationSeqs, id).Add(2)
	case BatchUpdateTypeTokenQuota:
		seq = getOrInitSeqCounter(&tokenMutationSeqs, id).Add(2)
	}
	return true, seq, nil
}

func drainStoresIntoInFlight() []batchFlushItem {
	batchAdmission.Lock()
	defer batchAdmission.Unlock()
	generation := sealQuotaJournal()
	for i := 0; i < BatchUpdateTypeCount; i++ {
		batchUpdateLocks[i].Lock()
	}
	batchItemsMu.Lock()

	for key, val := range batchUpdateStores[BatchUpdateTypeTokenQuota] {
		if val != 0 {
			batchInFlightItems = append(batchInFlightItems, batchFlushItem{
				BatchId:    quotaJournalID(generation, batchItemKindToken, key),
				Kind:       batchItemKindToken,
				TargetId:   key,
				QuotaDelta: val,
			})
		}
	}
	batchUpdateStores[BatchUpdateTypeTokenQuota] = make(map[int]int)

	for key, val := range batchUpdateStores[BatchUpdateTypeChannelUsedQuota] {
		if val != 0 {
			batchInFlightItems = append(batchInFlightItems, batchFlushItem{
				BatchId:    quotaJournalID(generation, batchItemKindChannel, key),
				Kind:       batchItemKindChannel,
				TargetId:   key,
				QuotaDelta: val,
			})
		}
	}
	batchUpdateStores[BatchUpdateTypeChannelUsedQuota] = make(map[int]int)

	userQuotaStore := batchUpdateStores[BatchUpdateTypeUserQuota]
	usedQuotaStore := batchUpdateStores[BatchUpdateTypeUsedQuota]
	reqCountStore := batchUpdateStores[BatchUpdateTypeRequestCount]
	userIDs := make(map[int]struct{}, len(userQuotaStore)+len(usedQuotaStore)+len(reqCountStore))
	for k := range userQuotaStore {
		userIDs[k] = struct{}{}
	}
	for k := range usedQuotaStore {
		userIDs[k] = struct{}{}
	}
	for k := range reqCountStore {
		userIDs[k] = struct{}{}
	}
	for uid := range userIDs {
		qd := userQuotaStore[uid]
		ud := usedQuotaStore[uid]
		rd := reqCountStore[uid]
		if qd == 0 && ud == 0 && rd == 0 {
			continue
		}
		batchInFlightItems = append(batchInFlightItems, batchFlushItem{
			BatchId:      quotaJournalID(generation, batchItemKindUser, uid),
			Kind:         batchItemKindUser,
			TargetId:     uid,
			QuotaDelta:   qd,
			UsedDelta:    ud,
			RequestDelta: rd,
		})
	}
	batchUpdateStores[BatchUpdateTypeUserQuota] = make(map[int]int)
	batchUpdateStores[BatchUpdateTypeUsedQuota] = make(map[int]int)
	batchUpdateStores[BatchUpdateTypeRequestCount] = make(map[int]int)

	batchInFlightItems = append(batchInFlightItems, pendingSharedQuota...)
	pendingSharedQuota = nil
	work := make([]batchFlushItem, len(batchInFlightItems))
	copy(work, batchInFlightItems)

	batchItemsMu.Unlock()
	for i := BatchUpdateTypeCount - 1; i >= 0; i-- {
		batchUpdateLocks[i].Unlock()
	}
	return work
}

func removeInFlightBatchItem(batchID string) {
	var posted batchFlushItem
	batchItemsMu.Lock()
	for i := range batchInFlightItems {
		if batchInFlightItems[i].BatchId == batchID {
			posted = batchInFlightItems[i]
			if i == 0 {
				batchInFlightItems[0] = batchFlushItem{}
				batchInFlightItems = batchInFlightItems[1:]
			} else {
				batchInFlightItems = append(batchInFlightItems[:i], batchInFlightItems[i+1:]...)
			}
			break
		}
	}
	batchCommitSeq.Add(1)
	batchItemsMu.Unlock()

	// A retry may succeed long after startup and after another node cached
	// the old SQL balance. Include confirmed commits recovered from panic.
	if posted.Kind != batchItemKindUser && posted.Kind != batchItemKindToken && posted.Cancellation == nil {
		return
	}
	target := replayCacheTarget{posted.Kind, posted.TargetId}
	redisDirtyMu.Lock()
	pending := pendingCacheReplays[target]
	_, replayed := pending[batchID]
	if replayed {
		delete(pending, batchID)
		if len(pending) == 0 {
			delete(pendingCacheReplays, target)
		}
	}
	redisDirtyMu.Unlock()
	if replayed || posted.Cancellation != nil || (common.RedisEnabled && !posted.SharedQuota && posted.QuotaDelta != 0) {
		invalidateReplayedCacheEntities([]batchFlushItem{posted})
	}
}

func executeBatchFlushItem(item batchFlushItem) error {
	if err := validateBatchFlushItem(item); err != nil {
		return err
	}
	if err := ensureBatchIdempotencyReady(DB); err != nil {
		return err
	}
	if item.Kind == batchItemKindVoid {
		return reverseSharedAdmission(item)
	}
	if item.Kind == batchItemKindSubscription || item.Kind == batchItemKindCancel {
		return applyRefundItems([]batchFlushItem{item})
	}
	var activeTx *gorm.DB
	txDB := DB.Set("newapi:batch_item", item).Set(batchSettingKeyID, item.BatchId).
		Set(batchSettingKeyPayload, batchFlushItemDigest(item)).
		Set(batchSettingKeyTxHold, &activeTx)
	defer func() {
		if r := recover(); r != nil {
			if activeTx != nil && activeTx.Statement != nil {
				if committer, ok := activeTx.Statement.ConnPool.(gorm.TxCommitter); ok && committer != nil {
					_ = committer.Rollback()
				}
			}
			panic(r)
		}
	}()

	var err error
	switch item.Kind {
	case batchItemKindToken:
		err = increaseTokenQuotaWithDB(txDB.Unscoped(), item.TargetId, item.QuotaDelta)
	case batchItemKindChannel:
		err = txDB.Model(&Channel{}).Where("id = ?", item.TargetId).Update("used_quota", gorm.Expr("used_quota + ?", item.QuotaDelta)).Error
	case batchItemKindUser:
		err = txDB.Unscoped().Model(&User{}).Where("id = ?", item.TargetId).Updates(map[string]interface{}{
			"quota":         gorm.Expr("quota + ?", item.QuotaDelta),
			"used_quota":    gorm.Expr("used_quota + ?", item.UsedDelta),
			"request_count": gorm.Expr("request_count + ?", item.RequestDelta),
		}).Error
	default:
		err = fmt.Errorf("unsupported batch flush item kind %q", item.Kind)
	}
	if errors.Is(err, errBatchAlreadyCommitted) {
		return nil
	}
	// A restart can load a WAL reference and its reversal together. If
	// the reversal already released this exact hold, the missing hold is
	// intentional and the attempted debit has been rolled back.
	if item.SharedQuota && item.QuotaDelta < 0 && errors.Is(err, errBatchPayloadConflict) &&
		isBatchRecordCommitted(batchFlushItem{BatchId: "v-" + item.BatchId, Kind: batchItemKindVoid, TargetId: item.TargetId, QuotaDelta: -item.QuotaDelta}) {
		return nil
	}
	return err
}

func batchUpdate() {
	batchUpdateExecMu.Lock()
	defer batchUpdateExecMu.Unlock()

	work := drainStoresIntoInFlight()
	if len(work) == 0 && !batchJournalPersisted.Load() {
		return
	}

	start := time.Now()
	batchLastAttemptUnix.Store(start.Unix())
	common.SysLog("batch update started")

	var currentItem batchFlushItem
	hadFailure := false
	// Keep recovery and the final cleanup decision inside the same window.
	locked := false
	defer func() {
		if locked {
			settlementJournalMu.Unlock()
		}
	}()

	defer func() {
		if r := recover(); r != nil {
			batchPanicCount.Add(1)
			common.SysError(fmt.Sprintf("batch update panic recovered: %v", r))
			// If the panic happened AFTER the database committed the current item,
			// remove it immediately so it is neither over-counted in pending nor retried.
			if currentItem.BatchId != "" && isBatchRecordCommitted(currentItem) {
				removeInFlightBatchItem(currentItem.BatchId)
			} else {
				batchRequeueCount.Add(1)
			}
			return
		}
		batchLastDurationMs.Store(time.Since(start).Milliseconds())
		primaryPath := getBatchJournalPath()
		anyCorrupt := hasAnyCorruptJournalPath()
		// Other files may already have all their receipts, even when one
		// unrelated target is still offline. Verify each file independently.
		if locked && batchJournalPersisted.Load() {
			allRemoved := true
			for _, candidate := range discoverBatchJournalFiles(primaryPath) {
				if !canSafelyDeleteJournalFile(candidate) {
					allRemoved = false
					continue
				}
				if err := os.Remove(candidate); err != nil && !errors.Is(err, os.ErrNotExist) {
					allRemoved = false
					common.SysError("failed to remove replayed batch update journal: " + err.Error())
				}
			}
			if allRemoved && !anyCorrupt && !hadFailure {
				batchJournalPersisted.Store(false)
			}
		}
		if !hadFailure {
			batchLastSuccessUnix.Store(time.Now().Unix())
			if !anyCorrupt {
				batchLastErrVal.Store("")
			}
			// Never prune idempotency receipts while any recovery journal or sidecar is still active or corrupt on disk.
			if batchPruneCounter.Add(1)%100 == 0 && DB != nil && !batchJournalPersisted.Load() && !anyCorrupt {
				if len(discoverBatchJournalFiles(primaryPath)) == 0 {
					cutoff := common.GetTimestamp() - 86400
					_ = DB.Session(&gorm.Session{NewDB: true}).Where("created_at < ?", cutoff).Delete(&BatchUpdateRecord{}).Error
				}
			}
		}
	}()

	// Replay both sides together, even if recovery merged their file with
	// other journals or one side was already committed by an older worker.
	var groups map[string][]batchFlushItem
	for _, item := range work {
		if item.RefundGroup == "" {
			continue
		}
		if groups == nil {
			groups = make(map[string][]batchFlushItem)
		}
		groups[item.RefundGroup] = append(groups[item.RefundGroup], item)
	}
	for _, item := range work {
		if item.RefundGroup != "" {
			group := groups[item.RefundGroup]
			if len(group) == 0 {
				continue
			}
			delete(groups, item.RefundGroup)
			if err := applyRefundItems(group); err != nil {
				hadFailure = true
				batchLastErrVal.Store(err.Error())
				batchRequeueCount.Add(1)
				continue
			}
			for _, entry := range group {
				removeInFlightBatchItem(entry.BatchId)
			}
			continue
		}
		currentItem = item
		err := executeBatchFlushItem(item)
		currentItem = batchFlushItem{}
		if err != nil {
			hadFailure = true
			batchLastErrVal.Store(err.Error())
			batchRequeueCount.Add(1)
			common.SysLog(fmt.Sprintf("batch update failed (kind=%s, id=%d, batch=%s), keeping in queue: %v",
				item.Kind, item.TargetId, item.BatchId, err))
			continue
		}
		removeInFlightBatchItem(item.BatchId)
	}
	if batchJournalPersisted.Load() {
		settlementJournalMu.Lock()
		locked = true
		for _, path := range discoverBatchJournalFiles(getBatchJournalPath()) {
			if isCorruptJournalPath(path) {
				continue
			}
			if err := retrySettlementJournal(path); err != nil {
				hadFailure = true
				batchLastErrVal.Store(err.Error())
				batchRequeueCount.Add(1)
			}
		}
	}
	common.SysLog("batch update finished")
}

func RecordExist(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func shouldUpdateRedis(fromDB bool, err error) bool {
	return common.RedisEnabled && fromDB && err == nil
}

// Keep sql import referenced cleanly across build configurations.
var _ *sql.DB
