package common

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

var RDB redis.UniversalClient
var RedisEnabled = true

// Mutation counters are local to a process. Only compare a cached snapshot
// against operations issued during the same counter lifetime.
var quotaSequenceGeneration atomic.Value
var quotaFillGeneration atomic.Uint64
var quotaFillGate sync.RWMutex

type quotaHashProgress struct {
	hid  string
	pcnt int64
}

var (
	quotaHashProgressMu  sync.RWMutex
	quotaHashProgressMap = make(map[string]quotaHashProgress)
)

func init() {
	ResetQuotaSequenceGeneration()
}

func ResetQuotaSequenceGeneration() {
	quotaFillGate.Lock()
	defer quotaFillGate.Unlock()
	quotaFillGeneration.Add(1)
	quotaSequenceGeneration.Store(GetUUID())
	quotaHashProgressMu.Lock()
	quotaHashProgressMap = make(map[string]quotaHashProgress)
	quotaHashProgressMu.Unlock()
}

func ForgetQuotaHashProgress(key string) {
	if key == "" {
		return
	}
	quotaHashProgressMu.Lock()
	delete(quotaHashProgressMap, key)
	quotaHashProgressMu.Unlock()
}

func HasQuotaHashProgress(key string) bool {
	if key == "" {
		return false
	}
	quotaHashProgressMu.RLock()
	_, ok := quotaHashProgressMap[key]
	quotaHashProgressMu.RUnlock()
	return ok
}

// QuotaHashMayExist avoids registering speculative holds against a missing
// hash when many requests arrive together. The Lua operation remains the
// authority on cache hits. Do not hold an account lock across that operation.
func QuotaHashMayExist(key string) bool {
	if HasQuotaHashProgress(key) || RDB == nil {
		return true
	}
	exists, err := RDB.Exists(context.Background(), key).Result()
	return err != nil || exists != 0
}

func loadQuotaHashProgress(key string) quotaHashProgress {
	quotaHashProgressMu.RLock()
	p := quotaHashProgressMap[key]
	quotaHashProgressMu.RUnlock()
	return p
}

func recordQuotaHashProgress(key, hid string, pcnt int64) {
	if key == "" || hid == "" || pcnt < 0 {
		return
	}
	quotaHashProgressMu.Lock()
	const maxProgressKeys = 65536
	cur, known := quotaHashProgressMap[key]
	if !known && len(quotaHashProgressMap) >= maxProgressKeys {
		// Forget a bounded fraction. A forgotten key takes the normal cold
		// path, including authoritative SQL enforcement of the quota floor.
		for stale := range quotaHashProgressMap {
			delete(quotaHashProgressMap, stale)
			if len(quotaHashProgressMap) <= maxProgressKeys*7/8 {
				break
			}
		}
	}
	if cur.hid != hid || pcnt > cur.pcnt {
		quotaHashProgressMap[key] = quotaHashProgress{hid: hid, pcnt: pcnt}
	}
	quotaHashProgressMu.Unlock()
}

func quotaSequenceStamp(seq uint64) string {
	return quotaSequenceGeneration.Load().(string) + ":" + strconv.FormatUint(seq, 10)
}

const fixedQuotaCacheOwner = "new-api:quota-cache:v1"

func quotaCacheOwner() string {
	return fixedQuotaCacheOwner
}

func RedisKeyCacheSeconds() int {
	return SyncFrequency
}

// InitRedisClient This function is called after init()
func InitRedisClient() (err error) {
	if os.Getenv("REDIS_CONN_STRING") == "" {
		RedisEnabled = false
		SysLog("REDIS_CONN_STRING not set, Redis is not enabled")
		return nil
	}
	if os.Getenv("SYNC_FREQUENCY") == "" {
		SysLog("SYNC_FREQUENCY not set, use default value 60")
		SyncFrequency = 60
	}
	SysLog("Redis is enabled")
	opt, err := redis.ParseURL(os.Getenv("REDIS_CONN_STRING"))
	if err != nil {
		FatalLog("failed to parse Redis connection string: " + err.Error())
	}
	opt.PoolSize = GetEnvOrDefault("REDIS_POOL_SIZE", 10)
	if GetEnvOrDefaultBool("REDIS_CLUSTER_ENABLED", false) {
		if opt.DB != 0 || opt.Network == "unix" {
			return errors.New("Redis Cluster requires a TCP endpoint and database 0")
		}
		RDB = redis.NewClusterClient(&redis.ClusterOptions{
			NewClient: newRedisClusterNode,
			Addrs:     []string{opt.Addr}, Username: opt.Username, Password: opt.Password,
			TLSConfig: opt.TLSConfig, PoolSize: opt.PoolSize, MinIdleConns: opt.MinIdleConns,
			DialTimeout: opt.DialTimeout, ReadTimeout: opt.ReadTimeout, WriteTimeout: opt.WriteTimeout,
			PoolTimeout: opt.PoolTimeout, IdleTimeout: opt.IdleTimeout, MaxConnAge: opt.MaxConnAge,
		})
	} else {
		RDB = redis.NewClient(opt)
	}
	RedisEnabled = true

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err = RDB.Ping(ctx).Result()
	if err != nil {
		FatalLog("Redis ping test failed: " + err.Error())
	}
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis connected to %s", opt.Addr))
		SysLog(fmt.Sprintf("Redis database: %d", opt.DB))
	}
	return err
}

func ParseRedisOption() *redis.Options {
	opt, err := redis.ParseURL(os.Getenv("REDIS_CONN_STRING"))
	if err != nil {
		FatalLog("failed to parse Redis connection string: " + err.Error())
	}
	return opt
}

func RedisSet(key string, value string, expiration time.Duration) error {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis SET: key=%s, value=%s, expiration=%v", key, value, expiration))
	}
	ctx := context.Background()
	return RDB.Set(ctx, key, value, expiration).Err()
}

func RedisGet(key string) (string, error) {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis GET: key=%s", key))
	}
	ctx := context.Background()
	val, err := RDB.Get(ctx, key).Result()
	return val, err
}

//func RedisExpire(key string, expiration time.Duration) error {
//	ctx := context.Background()
//	return RDB.Expire(ctx, key, expiration).Err()
//}
//
//func RedisGetEx(key string, expiration time.Duration) (string, error) {
//	ctx := context.Background()
//	return RDB.GetSet(ctx, key, expiration).Result()
//}

func RedisDel(key string) error {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis DEL: key=%s", key))
	}
	ctx := context.Background()
	return RDB.Del(ctx, key).Err()
}

// RedisInvalidateQuotaCache also revokes a pending cold read on another node.
func RedisInvalidateQuotaCache(key string) error {
	return RDB.Del(context.Background(), key, quotaFillTicket(key)).Err()
}

func RedisDelKey(key string) error {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis DEL Key: key=%s", key))
	}
	ctx := context.Background()
	return RDB.Del(ctx, key).Err()
}

func RedisHSetObj(key string, obj interface{}, expiration time.Duration) error {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis HSET: key=%s, obj=%+v, expiration=%v", key, obj, expiration))
	}
	ctx := context.Background()

	data := make(map[string]interface{})

	// 使用反射遍历结构体字段
	v := reflect.ValueOf(obj).Elem()
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		value := v.Field(i)

		// Skip DeletedAt field
		if field.Type.String() == "gorm.DeletedAt" {
			continue
		}

		// 处理指针类型
		if value.Kind() == reflect.Ptr {
			if value.IsNil() {
				data[field.Name] = ""
				continue
			}
			value = value.Elem()
		}

		// 处理布尔类型
		if value.Kind() == reflect.Bool {
			data[field.Name] = strconv.FormatBool(value.Bool())
			continue
		}

		// 其他类型直接转换为字符串
		data[field.Name] = fmt.Sprintf("%v", value.Interface())
	}

	txn := RDB.TxPipeline()
	txn.HSet(ctx, key, data)

	// 只有在 expiration 大于 0 时才设置过期时间
	if expiration > 0 {
		txn.Expire(ctx, key, expiration)
	}

	_, err := txn.Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to execute transaction: %w", err)
	}
	return nil
}

func RedisHGetObj(key string, obj interface{}) error {
	_, err := RedisHGetObjWithEpoch(key, obj)
	return err
}

func RedisHGetObjWithEpoch(key string, obj interface{}) (string, error) {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis HGETALL: key=%s", key))
	}
	ctx := context.Background()

	result, err := RDB.HGetAll(ctx, key).Result()
	if err != nil {
		return "", fmt.Errorf("failed to load hash from Redis: %w", err)
	}

	if len(result) == 0 {
		return "", fmt.Errorf("key %s not found in Redis", key)
	}

	// Handle both pointer and non-pointer values
	val := reflect.ValueOf(obj)
	if val.Kind() != reflect.Ptr {
		return "", fmt.Errorf("obj must be a pointer to a struct, got %T", obj)
	}

	v := val.Elem()
	if v.Kind() != reflect.Struct {
		return "", fmt.Errorf("obj must be a pointer to a struct, got pointer to %T", v.Interface())
	}

	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		fieldName := field.Name
		if value, ok := result[fieldName]; ok {
			fieldValue := v.Field(i)

			// Handle pointer types
			if fieldValue.Kind() == reflect.Ptr {
				if value == "" {
					continue
				}
				if fieldValue.IsNil() {
					fieldValue.Set(reflect.New(fieldValue.Type().Elem()))
				}
				fieldValue = fieldValue.Elem()
			}

			// Enhanced type handling for Token struct
			switch fieldValue.Kind() {
			case reflect.String:
				fieldValue.SetString(value)
			case reflect.Int, reflect.Int64:
				intValue, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					return "", fmt.Errorf("failed to parse int field %s: %w", fieldName, err)
				}
				fieldValue.SetInt(intValue)
			case reflect.Bool:
				boolValue, err := strconv.ParseBool(value)
				if err != nil {
					return "", fmt.Errorf("failed to parse bool field %s: %w", fieldName, err)
				}
				fieldValue.SetBool(boolValue)
			case reflect.Struct:
				// Special handling for gorm.DeletedAt
				if fieldValue.Type().String() == "gorm.DeletedAt" {
					if value != "" {
						timeValue, err := time.Parse(time.RFC3339, value)
						if err != nil {
							return "", fmt.Errorf("failed to parse DeletedAt field %s: %w", fieldName, err)
						}
						fieldValue.Set(reflect.ValueOf(gorm.DeletedAt{Time: timeValue, Valid: true}))
					}
				}
			default:
				return "", fmt.Errorf("unsupported field type: %s for field %s", fieldValue.Kind(), fieldName)
			}
		}
	}

	return result["_epoch"], nil
}

// RedisIncr Add this function to handle atomic increments
func RedisIncr(key string, delta int64) error {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis INCR: key=%s, delta=%d", key, delta))
	}
	// 检查键的剩余生存时间
	ttlCmd := RDB.TTL(context.Background(), key)
	ttl, err := ttlCmd.Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("failed to get TTL: %w", err)
	}

	// 只有在 key 存在且有 TTL 时才需要特殊处理
	if ttl > 0 {
		ctx := context.Background()
		// 开始一个Redis事务
		txn := RDB.TxPipeline()

		// 减少余额
		decrCmd := txn.IncrBy(ctx, key, delta)
		if err := decrCmd.Err(); err != nil {
			return err // 如果减少失败，则直接返回错误
		}

		// 重新设置过期时间，使用原来的过期时间
		txn.Expire(ctx, key, ttl)

		// 执行事务
		_, err = txn.Exec(ctx)
		return err
	}
	return nil
}

var (
	redisLuaHIncrIfExists = redis.NewScript(`
redis.call('DEL', KEYS[2])
if redis.call('EXISTS', KEYS[1]) == 0 then
	return 0
end
if ARGV[5] ~= nil and ARGV[5] ~= '' then
	local ep = redis.call('HGET', KEYS[1], '_epoch')
	if ep ~= false and ep ~= 'mutated' then
		local curEp = tonumber(ep)
		local minEp = tonumber(ARGV[5])
		if curEp ~= nil and minEp ~= nil and curEp < minEp then
			redis.call('DEL', KEYS[1])
			return 0
		end
	end
end
if ARGV[6] ~= nil and ARGV[6] ~= '' then
	local generation, opSeq = string.match(ARGV[6], '^([^:]+):(%d+)$')
	local rawSeq = redis.call('HGET', KEYS[1], '_seq')
	local baseGeneration, baseSeq = string.match(rawSeq or '', '^([^:]+):(%d+)$')
	if not generation or baseGeneration ~= generation then
		-- A peer's snapshot may already contain this SQL change.
		redis.call('DEL', KEYS[1])
		return 0
	end
	if tonumber(baseSeq) >= tonumber(opSeq) then
		return 1
	end
end
redis.call('HINCRBY', KEYS[1], ARGV[1], tonumber(ARGV[2]))
if ARGV[3] ~= nil and ARGV[3] ~= '' then
	redis.call('HINCRBY', KEYS[1], ARGV[3], tonumber(ARGV[4]))
end
redis.call('HSET', KEYS[1], '_epoch', 'mutated')
return 1
`)

	redisLuaHSetIfExists = redis.NewScript(`
redis.call('DEL', KEYS[2])
if redis.call('EXISTS', KEYS[1]) == 0 then
	return 0
end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
return 1
`)

	// KEYS[1]: hash key
	// ARGV[1]: balance field (e.g. "Quota" or "RemainQuota")
	// ARGV[2]: delta (positive integer to deduct)
	// ARGV[3]: enforceFloor ("1" = require current - delta >= minAfter, "0" = allow arbitrary negative)
	// ARGV[4]: optional usedField (e.g. "UsedQuota" or "")
	// ARGV[5]: optional statusField (e.g. "Status" or "")
	// ARGV[6]: optional requiredStatus (e.g. "1" or "")
	// ARGV[7]: minAfter (minimum allowed post-deduction balance when enforceFloor == "1", e.g. "0" or "-25000")
	// ARGV[8]: optional minValidEpoch (rejects and evicts stale async cache refills from an older epoch)
	// Returns: {status, balance}
	//   status =  0: cache miss (key or field absent, or stale epoch evicted)
	//   status = -2: status mismatch (e.g. token disabled/exhausted)
	//   status = -1: insufficient balance (unchanged)
	//   status =  1: deducted successfully, balance is new value
	redisLuaAtomicDecrQuota = redis.NewScript(`
redis.call('DEL', KEYS[2])
if redis.call('EXISTS', KEYS[1]) == 0 then
	return {0, 0}
end
if ARGV[8] ~= nil and ARGV[8] ~= '' then
	local ep = redis.call('HGET', KEYS[1], '_epoch')
	if ep ~= false and ep ~= 'mutated' then
		local curEp = tonumber(ep)
		local minEp = tonumber(ARGV[8])
		if curEp ~= nil and minEp ~= nil and curEp < minEp then
			redis.call('DEL', KEYS[1])
			return {0, 0}
		end
	end
end
local curHid = redis.call('HGET', KEYS[1], '_hid')
local expectedHid = ARGV[10] or ''
if expectedHid ~= '' then
	if ARGV[12] == '1' and curHid ~= expectedHid then
		redis.call('DEL', KEYS[1])
		return {0, 0}
	end
	if curHid == expectedHid and ARGV[9] ~= nil and ARGV[9] ~= '' then
		local curPcnt = tonumber(redis.call('HGET', KEYS[1], '_pcnt:' .. ARGV[9])) or 0
		local minPcnt = tonumber(ARGV[11]) or 0
		if curPcnt < minPcnt then
			redis.call('DEL', KEYS[1])
			return {0, 0}
		end
	end
end
if ARGV[5] ~= '' and ARGV[6] ~= '' then
	local st = redis.call('HGET', KEYS[1], ARGV[5])
	if st ~= false and st ~= ARGV[6] then
		return {-2, 0}
	end
end
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if raw == false then
	return {0, 0}
end
local current = tonumber(raw)
if current == nil then
	return {0, 0}
end
local delta = tonumber(ARGV[2])
local minAfter = tonumber(ARGV[7]) or 0
local enforceFloor = ARGV[3] == '1'
if not enforceFloor then
	local unlim = redis.call('HGET', KEYS[1], 'UnlimitedQuota')
	if unlim ~= false and unlim ~= 'true' then
		enforceFloor = true
	end
end
if enforceFloor and (current - delta) < minAfter then
	local outHid = curHid
	if not outHid then outHid = '' end
	local curPcnt = 0
	if ARGV[9] ~= nil and ARGV[9] ~= '' then
		curPcnt = tonumber(redis.call('HGET', KEYS[1], '_pcnt:' .. ARGV[9])) or 0
	end
	return {-1, current, outHid, curPcnt}
end
local updated = redis.call('HINCRBY', KEYS[1], ARGV[1], -delta)
if ARGV[4] ~= '' then
	redis.call('HINCRBY', KEYS[1], ARGV[4], delta)
end
if not curHid or curHid == '' then
	curHid = ARGV[13] or ''
	if curHid ~= '' then
		redis.call('HSET', KEYS[1], '_hid', curHid)
	end
end
local pcnt = 0
if ARGV[9] ~= nil and ARGV[9] ~= '' then
	pcnt = redis.call('HINCRBY', KEYS[1], '_pcnt:' .. ARGV[9], 1)
end
redis.call('HSET', KEYS[1], '_epoch', 'mutated')
return {1, updated, curHid, pcnt}
`)

	redisUpgradeEpochPipelineScript = `
local raw = redis.call('HGET', KEYS[1], '_epoch')
if raw == false or raw == 'mutated' then
	return 0
end
local cur = tonumber(raw)
local incoming = tonumber(ARGV[1])
if cur ~= nil and incoming ~= nil and cur < incoming then
	redis.call('HSET', KEYS[1], '_epoch', ARGV[1])
	if ARGV[2] ~= nil and ARGV[2] ~= '' then
		redis.call('HSET', KEYS[1], '_seq', ARGV[2])
	end
	local i = 3
	while i <= #ARGV do
		redis.call('HSET', KEYS[1], ARGV[i], ARGV[i+1])
		i = i + 2
	end
	return 1
end
return 0
`
)

const (
	RedisQuotaCacheMiss      = 0
	RedisQuotaDeductOK       = 1
	RedisQuotaInsufficient   = -1
	RedisQuotaStatusMismatch = -2
)

// RedisHSetObjPreserveFields writes all struct fields to a Redis hash while using
// HSETNX for preserveFields so concurrent in-flight atomic quota deductions are
// never overwritten by a late DB cache-fill goroutine.
func RedisHSetObjPreserveFields(key string, obj interface{}, expiration time.Duration, preserveFields ...string) error {
	return RedisHSetObjPreserveFieldsWithEpoch(key, obj, expiration, 0, false, preserveFields...)
}

func RedisHSetObjPreserveFieldsWithEpoch(key string, obj interface{}, expiration time.Duration, epoch uint64, hasEpoch bool, preserveFields ...string) error {
	return RedisHSetObjPreserveFieldsWithMeta(key, obj, expiration, epoch, hasEpoch, 0, false, preserveFields...)
}

// RedisHSetObjPreserveFieldsWithMeta writes struct fields to a Redis hash while preserving live quota fields,
// stamping generation epoch (_epoch) and snapshot mutation sequence (_seq).
func RedisHSetObjPreserveFieldsWithMeta(key string, obj interface{}, expiration time.Duration, epoch uint64, hasEpoch bool, snapSeq uint64, hasSeq bool, preserveFields ...string) error {
	txn := buildHashWrite(key, obj, expiration, epoch, hasEpoch, snapSeq, hasSeq, preserveFields...)
	if _, err := txn.Exec(context.Background()); err != nil {
		return fmt.Errorf("failed to execute transaction: %w", err)
	}
	return nil
}

const quotaPurgeVersion = fixedQuotaCacheOwner + ":purge"

// Wrap `key` in a Redis hash tag `{...}` so `key` (which contains no braces),
// its fill ticket, and its staging hash always map to the exact same CRC16 slot.
func quotaFillTicket(key string) string { return fixedQuotaCacheOwner + ":fill:{" + key + "}" }

// A cold reader obtains a short-lived ticket before reading SQL. A write,
// invalidation or newer reader revokes it, even if the hash does not exist.
type QuotaCacheFill struct {
	client             redis.UniversalClient
	key, ticket, purge string
	generation         uint64
}

func BeginQuotaCacheFill(key string) *QuotaCacheFill {
	if !RedisEnabled || RDB == nil {
		return nil
	}
	f := &QuotaCacheFill{client: RDB, key: key, ticket: GetUUID(), generation: quotaFillGeneration.Load()}
	ctx := context.Background()
	purge, err := f.client.Get(ctx, quotaPurgeVersion).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil
	}
	if err := f.client.Set(ctx, quotaFillTicket(key), f.ticket, 30*time.Second).Err(); err != nil && !errors.Is(err, redis.Nil) {
		return nil
	}
	f.purge = purge
	return f
}

// Stage the whole hash in one same-slot transaction. Publication is conditional
// on the shared ticket (which RedisPurgeQuotaCaches and invalidations delete).
// Never merge stale status or other metadata into an existing hash.
const publishColdQuota = `
if redis.call('GET', KEYS[2]) == ARGV[1] then
	redis.call('DEL', KEYS[2])
	if redis.call('EXISTS', KEYS[1]) == 0 and redis.call('HLEN', KEYS[3]) == tonumber(ARGV[2]) then
		redis.call('RENAME', KEYS[3], KEYS[1])
		if tonumber(ARGV[3]) > 0 then
			redis.call('EXPIRE', KEYS[1], ARGV[3])
		else
			redis.call('PERSIST', KEYS[1])
		end
		return 1
	end
end
redis.call('DEL', KEYS[3])
return 0
`

// QueueQuotaCacheFill is for already materialized cold snapshots. Database
// readers start their ticket before the query and supply a live validity check.
func QueueQuotaCacheFill(key string, obj any, epoch, seq uint64, fields ...string) {
	BeginQuotaCacheFill(key).Queue(obj, epoch, seq, nil, fields...)
}

func (f *QuotaCacheFill) Queue(obj any, epoch, seq uint64, valid func() bool, fields ...string) {
	f.publish(obj, epoch, seq, valid, true, fields...)
}

// Publish synchronously for a cold reservation that is about to retry Lua.
// A revoked ticket leaves the existing hash (or a miss) for that retry.
func (f *QuotaCacheFill) Publish(obj any, epoch, seq uint64, valid func() bool, fields ...string) {
	f.publish(obj, epoch, seq, valid, false, fields...)
}

func (f *QuotaCacheFill) publish(obj any, epoch, seq uint64, valid func() bool, async bool, fields ...string) {
	if f == nil || seq%2 != 0 || f.generation != quotaFillGeneration.Load() {
		return
	}
	// Freeze values on the reader. Workers must not reference mutable structs,
	// global Redis clients or process-local sequence maps after a restart.
	ctx := context.Background()
	stage := fixedQuotaCacheOwner + ":stage:{" + f.key + "}:" + f.ticket
	txn := f.client.TxPipeline()
	data := redisHashValues(obj)
	data["_hid"] = GetUUID()
	data["_epoch"] = epoch
	data["_seq"] = quotaSequenceStamp(seq)
	data["_quota_owner"] = quotaCacheOwner()
	size := len(data)
	for _, name := range fields {
		if value, ok := data[name]; ok {
			txn.HSetNX(ctx, stage, name, value)
			delete(data, name)
		}
	}
	txn.HSet(ctx, stage, data)
	txn.Expire(ctx, stage, 30*time.Second)
	txn.Eval(ctx, publishColdQuota, []string{f.key, quotaFillTicket(f.key), stage}, f.ticket, size, RedisKeyCacheSeconds())
	execute := func() {
		quotaFillGate.RLock()
		defer quotaFillGate.RUnlock()
		if f.generation != quotaFillGeneration.Load() || (valid != nil && !valid()) {
			return
		}
		curPurge, err := f.client.Get(ctx, quotaPurgeVersion).Result()
		if (err != nil && !errors.Is(err, redis.Nil)) || curPurge != f.purge {
			return
		}
		if _, err := txn.Exec(ctx); err != nil && !errors.Is(err, redis.ErrClosed) {
			SysLog("failed to populate quota cache: " + err.Error())
		}
	}
	if async {
		gopool.Go(execute)
	} else {
		execute()
	}
}

func redisHashValues(obj any) map[string]any {
	values := make(map[string]any)
	v := reflect.ValueOf(obj).Elem()
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		value := v.Field(i)

		if field.Type.String() == "gorm.DeletedAt" {
			continue
		}

		var formatted interface{}
		if value.Kind() == reflect.Ptr {
			if value.IsNil() {
				formatted = ""
			} else {
				elem := value.Elem()
				if elem.Kind() == reflect.Bool {
					formatted = strconv.FormatBool(elem.Bool())
				} else {
					formatted = fmt.Sprintf("%v", elem.Interface())
				}
			}
		} else if value.Kind() == reflect.Bool {
			formatted = strconv.FormatBool(value.Bool())
		} else {
			formatted = fmt.Sprintf("%v", value.Interface())
		}

		values[field.Name] = formatted
	}
	return values
}

func buildHashWrite(key string, obj any, expiration time.Duration, epoch uint64, hasEpoch bool, snapSeq uint64, hasSeq bool, preserveFields ...string) redis.Pipeliner {
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis HSET (preserve %v, epoch=%d, seq=%d): key=%s, expiration=%v", preserveFields, epoch, snapSeq, key, expiration))
	}
	ctx := context.Background()

	preserveSet := make(map[string]struct{}, len(preserveFields))
	for _, f := range preserveFields {
		preserveSet[f] = struct{}{}
	}

	regularData := make(map[string]interface{})
	preservedData := make(map[string]interface{}, len(preserveFields))

	for name, formatted := range redisHashValues(obj) {
		if _, keep := preserveSet[name]; keep {
			preservedData[name] = formatted
		} else {
			regularData[name] = formatted
		}
	}

	if hasSeq {
		regularData["_quota_owner"] = quotaCacheOwner()
	}
	if len(preserveFields) == 0 {
		if hasEpoch {
			regularData["_epoch"] = strconv.FormatUint(epoch, 10)
		}
		if hasSeq {
			regularData["_seq"] = quotaSequenceStamp(snapSeq)
		}
	}

	txn := RDB.TxPipeline()
	if hasSeq {
		txn.Del(ctx, quotaFillTicket(key))
	}
	if len(regularData) > 0 {
		txn.HSet(ctx, key, regularData)
	}
	if hasSeq {
		txn.HSetNX(ctx, key, "_hid", GetUUID())
	}
	for fieldName, fieldVal := range preservedData {
		txn.HSetNX(ctx, key, fieldName, fieldVal)
	}
	if len(preserveFields) > 0 {
		seqStr := ""
		if hasSeq {
			seqStr = quotaSequenceStamp(snapSeq)
			txn.HSetNX(ctx, key, "_seq", seqStr)
		}
		if hasEpoch {
			epochStr := strconv.FormatUint(epoch, 10)
			txn.HSetNX(ctx, key, "_epoch", epochStr)
			evalArgs := make([]interface{}, 0, 2+len(preservedData)*2)
			evalArgs = append(evalArgs, epochStr, seqStr)
			for fieldName, fieldVal := range preservedData {
				evalArgs = append(evalArgs, fieldName, fieldVal)
			}
			txn.Eval(ctx, redisUpgradeEpochPipelineScript, []string{key}, evalArgs...)
		}
	}
	if expiration > 0 {
		txn.Expire(ctx, key, expiration)
	}

	return txn
}

func RedisAtomicDecrHashQuota(key, balanceField string, delta int64, enforceFloor bool, usedField, statusField, requiredStatus string) (int, int64, error) {
	return RedisAtomicDecrHashQuotaWithMinAndEpoch(key, balanceField, delta, enforceFloor, 0, usedField, statusField, requiredStatus, 0)
}

func RedisAtomicDecrHashQuotaWithMin(key, balanceField string, delta int64, enforceFloor bool, minAfter int64, usedField, statusField, requiredStatus string) (int, int64, error) {
	return RedisAtomicDecrHashQuotaWithMinAndEpoch(key, balanceField, delta, enforceFloor, minAfter, usedField, statusField, requiredStatus, 0)
}

func RedisAtomicDecrHashQuotaWithMinAndEpoch(key, balanceField string, delta int64, enforceFloor bool, minAfter int64, usedField, statusField, requiredStatus string, minValidEpoch uint64) (int, int64, error) {
	return RedisAtomicDecrHashQuotaWithReplicaGuard(key, balanceField, delta, enforceFloor, minAfter, usedField, statusField, requiredStatus, minValidEpoch, false)
}

func RedisAtomicDecrHashQuotaWithReplicaGuard(key, balanceField string, delta int64, enforceFloor bool, minAfter int64, usedField, statusField, requiredStatus string, minValidEpoch uint64, requireKnownHash bool) (int, int64, error) {
	if !RedisEnabled || RDB == nil {
		return RedisQuotaCacheMiss, 0, fmt.Errorf("redis is not enabled")
	}
	floorFlag := "0"
	if enforceFloor {
		floorFlag = "1"
	}
	minEpochArg := ""
	if minValidEpoch > 0 {
		minEpochArg = strconv.FormatUint(minValidEpoch, 10)
	}
	procGen, _ := quotaSequenceGeneration.Load().(string)
	prog := loadQuotaHashProgress(key)
	requireHidFlag := "0"
	// Batch reservations have a cross-node SQL floor. A different hash can
	// be a legitimate peer refill, so do not evict that peer's live balance.
	if requireKnownHash && !BatchUpdateEnabled {
		requireHidFlag = "1"
	}
	res, err := redisLuaAtomicDecrQuota.Run(
		context.Background(),
		RDB,
		[]string{key, quotaFillTicket(key)},
		balanceField,
		delta,
		floorFlag,
		usedField,
		statusField,
		requiredStatus,
		minAfter,
		minEpochArg,
		procGen,
		prog.hid,
		prog.pcnt,
		requireHidFlag,
		GetUUID(),
	).Slice()
	if err != nil {
		return RedisQuotaCacheMiss, 0, err
	}
	if len(res) < 2 {
		return RedisQuotaCacheMiss, 0, fmt.Errorf("unexpected lua result length: %d", len(res))
	}
	status, _ := res[0].(int64)
	balance, _ := res[1].(int64)
	if status == RedisQuotaCacheMiss {
		ForgetQuotaHashProgress(key)
	} else if len(res) >= 4 {
		hid, _ := res[2].(string)
		pcnt, _ := res[3].(int64)
		if hid != "" {
			recordQuotaHashProgress(key, hid, pcnt)
		}
	}
	return int(status), balance, nil
}

func RedisHIncrBy(key, field string, delta int64) error {
	_, err := RedisHIncrByWithEpoch(key, field, delta, 0)
	return err
}

func RedisHIncrByWithEpoch(key, field string, delta int64, minValidEpoch uint64) (bool, error) {
	return RedisHIncrByTwoFieldsWithEpochAndSeq(key, field, delta, "", 0, minValidEpoch, 0)
}

func RedisHIncrByWithEpochAndSeq(key, field string, delta int64, minValidEpoch uint64, opSeq uint64) (bool, error) {
	return RedisHIncrByTwoFieldsWithEpochAndSeq(key, field, delta, "", 0, minValidEpoch, opSeq)
}

func RedisHIncrByTwoFieldsWithEpoch(key, field1 string, delta1 int64, field2 string, delta2 int64, minValidEpoch uint64) (bool, error) {
	return RedisHIncrByTwoFieldsWithEpochAndSeq(key, field1, delta1, field2, delta2, minValidEpoch, 0)
}

func RedisHIncrByTwoFieldsWithEpochAndSeq(key, field1 string, delta1 int64, field2 string, delta2 int64, minValidEpoch uint64, opSeq uint64) (bool, error) {
	if !RedisEnabled || RDB == nil {
		return false, nil
	}
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis HINCRBY: key=%s, f1=%s(%d), f2=%s(%d), minEpoch=%d, opSeq=%d", key, field1, delta1, field2, delta2, minValidEpoch, opSeq))
	}
	minEpochArg := ""
	if minValidEpoch > 0 {
		minEpochArg = strconv.FormatUint(minValidEpoch, 10)
	}
	opSeqArg := ""
	if opSeq > 0 {
		opSeqArg = quotaSequenceStamp(opSeq)
	}
	val, err := redisLuaHIncrIfExists.Run(context.Background(), RDB, []string{key, quotaFillTicket(key)}, field1, delta1, field2, delta2, minEpochArg, opSeqArg).Int64()
	if err != nil {
		return false, err
	}
	return val == 1, nil
}

// Check ownership and delete in the same operation. The generic user: and
// token: prefixes can also contain records belonging to other applications.
var purgeQuotaHash = redis.NewScript(`
if redis.call('TYPE', KEYS[1]).ok == 'hash' and redis.call('HGET', KEYS[1], '_quota_owner') == ARGV[1] then
	return redis.call('DEL', KEYS[1])
end
return 0
`)

func RedisPurgeQuotaCaches() error {
	quotaFillGeneration.Add(1)
	if !RedisEnabled || RDB == nil {
		return errors.New("quota cache is unavailable")
	}
	ctx := context.Background()
	owner := quotaCacheOwner()
	// Change the shared generation first, then revoke all outstanding fill
	// tickets before scanning quota hashes so in-flight cold fills cannot land after purge.
	if err := RDB.Set(ctx, quotaPurgeVersion, GetUUID(), 0).Err(); err != nil {
		return err
	}
	for _, pattern := range []string{fixedQuotaCacheOwner + ":fill:*", "user:*", "token:*"} {
		isTicket := pattern == fixedQuotaCacheOwner+":fill:*"
		// Finish the ticket pass on every primary before touching any hash.
		err := cachex.ScanRedisKeys(ctx, RDB, pattern, 200, func(node redis.Cmdable, keys []string) error {
			pipe := node.Pipeline()
			for _, key := range keys {
				if isTicket {
					pipe.Del(ctx, key)
				} else {
					purgeQuotaHash.Eval(ctx, pipe, []string{key}, owner)
				}
			}
			_, err := pipe.Exec(ctx)
			return err
		})
		if err != nil {
			return err
		}
	}
	quotaHashProgressMu.Lock()
	quotaHashProgressMap = make(map[string]quotaHashProgress)
	quotaHashProgressMu.Unlock()
	return nil
}

func RedisHSetField(key, field string, value interface{}) error {
	if !RedisEnabled || RDB == nil {
		return nil
	}
	if DebugEnabled {
		SysLog(fmt.Sprintf("Redis HSET field: key=%s, field=%s, value=%v", key, field, value))
	}
	return redisLuaHSetIfExists.Run(context.Background(), RDB, []string{key, quotaFillTicket(key)}, field, fmt.Sprintf("%v", value)).Err()
}
