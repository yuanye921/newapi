package model

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Suspend a real cold-cache fill after the worker's local checks, immediately
// before Redis receives it. Let all other commands go through normally.
type delayedQuotaFill struct {
	key                        string
	started, release, finished chan struct{}
	start, finish              sync.Once
}

func (h *delayedQuotaFill) matches(cmd redis.Cmder) bool {
	args := cmd.Args()
	return (cmd.Name() == "evalsha" || cmd.Name() == "eval") && len(args) > 5 && fmt.Sprint(args[2]) == "3" && args[3] == h.key
}
func (*delayedQuotaFill) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*delayedQuotaFill) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (h *delayedQuotaFill) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	for _, cmd := range cmds {
		if h.matches(cmd) {
			h.start.Do(func() { close(h.started); <-h.release })
		}
	}
	return ctx, nil
}
func (h *delayedQuotaFill) AfterProcessPipeline(_ context.Context, cmds []redis.Cmder) error {
	for _, cmd := range cmds {
		if h.matches(cmd) && cmd.Err() == nil {
			h.finish.Do(func() { close(h.finished) })
		}
	}
	return nil
}

func TestFinalChargeDelayedCacheFill(t *testing.T) {
	for _, mode := range []string{"purge", "token revoked", "other node", "live credit"} {
		t.Run(mode, func(t *testing.T) {
			server, u, token := setupQuotaCache(t)
			key := getUserCacheKey(u.Id)
			if mode == "token revoked" {
				key = "token:" + common.GenerateHMAC(token.Key)
			}
			hook := &delayedQuotaFill{key: key, started: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
			common.RDB.AddHook(hook)
			resume := sync.OnceFunc(func() { close(hook.release) })
			defer resume()
			if mode == "token revoked" {
				_, err := GetTokenByKey(token.Key, false)
				require.NoError(t, err)
			} else {
				_, err := GetUserCache(u.Id)
				require.NoError(t, err)
			}
			select {
			case <-hook.started:
			case <-time.After(5 * time.Second):
				t.Fatal("quota fill did not start")
			}
			switch mode {
			case "purge":
				require.NoError(t, DB.Model(&u).Update("quota", 2000).Error)
				require.NoError(t, common.RedisPurgeQuotaCaches())
			case "token revoked":
				require.NoError(t, token.Delete())
			case "other node":
				require.NoError(t, DB.Model(&u).Update("quota", 2000).Error)
				// Invalidate through Redis only, without changing this process's epoch.
				require.NoError(t, common.RedisInvalidateQuotaCache(key))
			case "live credit":
				require.NoError(t, IncreaseUserQuota(u.Id, 1000, false))
			}
			resume()
			select {
			case <-hook.finished:
			case <-time.After(5 * time.Second):
				t.Fatal("quota fill did not finish")
			}
			assert.False(t, server.Exists(key))
			if mode == "token revoked" {
				_, err := ValidateUserToken(token.Key)
				assert.ErrorIs(t, err, ErrTokenInvalid)
			} else {
				q, err := GetUserQuota(u.Id, false)
				require.NoError(t, err)
				if mode == "live credit" {
					assert.Equal(t, 12000, q)
				} else {
					assert.Equal(t, 2000, q)
				}
			}
		})
	}
}

func TestFinalChargeFreshCacheFill(t *testing.T) {
	server, u, _ := setupQuotaCache(t)
	key := getUserCacheKey(u.Id)
	hook := &delayedQuotaFill{key: key, started: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	close(hook.release)
	common.RDB.AddHook(hook)
	_, err := GetUserCache(u.Id)
	require.NoError(t, err)
	select {
	case <-hook.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("fresh quota fill did not finish")
	}
	require.True(t, server.Exists(key))
	assert.Equal(t, "11000", server.HGet(key, "Quota"))
	assert.Equal(t, fmt.Sprint(common.UserStatusEnabled), server.HGet(key, "Status"))
}

// A missing Redis key can be observed while another request is still waiting
// for its own cache-miss reply. That first attempt has not spent anything.
func TestFinalChargeConcurrentCacheMiss(t *testing.T) {
	for _, scope := range []string{"wallet", "token"} {
		t.Run(scope, func(t *testing.T) {
			server, u, token := setupQuotaCache(t)
			reserve := func(q int) (int, error) {
				if scope == "token" {
					return PreConsumeTokenRemainQuota(token.Id, token.Key, q, false)
				}
				return PreConsumeUserQuota(u.Id, q)
			}
			_, err := reserve(1000)
			require.NoError(t, err)
			FlushBatchUpdate()
			server.FlushAll()
			var nestedErr error
			var nested bool
			common.RDB.AddHook(&quotaAfterDebitHook{afterDebit: func() {
				nested = true
				_, nestedErr = reserve(1000)
			}})
			_, err = reserve(9000)
			require.True(t, nested)
			require.NoError(t, nestedErr)
			require.NoError(t, err)
			_, err = reserve(1)
			FlushBatchUpdate()
			if scope == "token" {
				assert.ErrorIs(t, err, ErrInsufficientTokenQuota)
				require.NoError(t, DB.First(&token, token.Id).Error)
				assert.Zero(t, token.RemainQuota)
				assert.Equal(t, 11000, token.UsedQuota)
			} else {
				assert.ErrorIs(t, err, ErrInsufficientUserQuota)
				require.NoError(t, DB.First(&u, u.Id).Error)
				assert.Zero(t, u.Quota)
			}
		})
	}
}

func redisClusterHashTag(key string) string {
	open := -1
	for i := 0; i < len(key); i++ {
		if key[i] == '{' {
			open = i
			break
		}
	}
	if open >= 0 {
		for j := open + 1; j < len(key); j++ {
			if key[j] == '}' {
				if j > open+1 {
					return key[open+1 : j]
				}
				break
			}
		}
	}
	return key
}

type sameSlotVerifyHook struct {
	mu         sync.Mutex
	violations []string
}

func (h *sameSlotVerifyHook) checkCmd(cmd redis.Cmder) {
	args := cmd.Args()
	switch cmd.Name() {
	case "eval", "evalsha":
		if len(args) < 4 {
			return
		}
		var n int
		_, _ = fmt.Sscan(fmt.Sprint(args[2]), &n)
		if n <= 1 || len(args) < 3+n {
			return
		}
		base := redisClusterHashTag(fmt.Sprint(args[3]))
		for i := 1; i < n; i++ {
			other := redisClusterHashTag(fmt.Sprint(args[3+i]))
			if other != base {
				h.mu.Lock()
				h.violations = append(h.violations, fmt.Sprintf("eval keys %v vs %v", args[3], args[3+i]))
				h.mu.Unlock()
			}
		}
	case "del":
		if len(args) <= 2 {
			return
		}
		base := redisClusterHashTag(fmt.Sprint(args[1]))
		for i := 2; i < len(args); i++ {
			other := redisClusterHashTag(fmt.Sprint(args[i]))
			if other != base {
				h.mu.Lock()
				h.violations = append(h.violations, fmt.Sprintf("del keys %v vs %v", args[1], args[i]))
				h.mu.Unlock()
			}
		}
	}
}

func (h *sameSlotVerifyHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	h.checkCmd(cmd)
	return ctx, nil
}
func (*sameSlotVerifyHook) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (h *sameSlotVerifyHook) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	if len(cmds) > 1 && cmds[0].Name() == "multi" {
		var base string
		for _, cmd := range cmds {
			args := cmd.Args()
			switch cmd.Name() {
			case "multi", "exec":
				continue
			case "eval", "evalsha":
				h.checkCmd(cmd)
				if len(args) > 3 {
					tag := redisClusterHashTag(fmt.Sprint(args[3]))
					if base == "" {
						base = tag
					} else if tag != base {
						h.mu.Lock()
						h.violations = append(h.violations, fmt.Sprintf("tx key %s vs %s", base, tag))
						h.mu.Unlock()
					}
				}
			default:
				if len(args) > 1 {
					tag := redisClusterHashTag(fmt.Sprint(args[1]))
					if base == "" {
						base = tag
					} else if tag != base {
						h.mu.Lock()
						h.violations = append(h.violations, fmt.Sprintf("tx key %s vs %s", base, tag))
						h.mu.Unlock()
					}
				}
			}
		}
	}
	for _, cmd := range cmds {
		h.checkCmd(cmd)
	}
	return ctx, nil
}
func (*sameSlotVerifyHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestFinalChargeSelectUpdateAndClusterHashSlots(t *testing.T) {
	server, u, token := setupQuotaCache(t)
	common.BatchUpdateEnabled = false
	slotHook := &sameSlotVerifyHook{}
	common.RDB.AddHook(slotHook)

	tokenRedisKey := "token:" + common.GenerateHMAC(token.Key)
	delay := &delayedQuotaFill{key: tokenRedisKey, started: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	common.RDB.AddHook(delay)
	resume := sync.OnceFunc(func() { close(delay.release) })
	defer resume()

	_, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	select {
	case <-delay.started:
	case <-time.After(5 * time.Second):
		t.Fatal("cold token fill did not start")
	}

	// Peer deducts token balance to 2,000, while local status/access update runs without Key populated.
	require.NoError(t, DB.Model(&Token{}).Where("id = ?", token.Id).Updates(map[string]any{
		"remain_quota": 2000,
		"used_quota":   9000,
	}).Error)
	partial := Token{Id: token.Id, Status: common.TokenStatusEnabled, AccessedTime: common.GetTimestamp()}
	require.NoError(t, partial.SelectUpdate())

	resume()
	select {
	case <-delay.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("cold token fill did not finish")
	}

	assert.False(t, server.Exists(tokenRedisKey))
	gotTok, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, 2000, gotTok.RemainQuota)

	// Exercise user reservation, increment, field update, and purge under the same-slot verifier.
	_, err = PreConsumeUserQuota(u.Id, 1000)
	require.NoError(t, err)
	require.NoError(t, IncreaseUserQuota(u.Id, 500, false))
	require.NoError(t, UpdateUserGroupCache(u.Id, "vip"))
	require.NoError(t, common.RedisPurgeQuotaCaches())

	slotHook.mu.Lock()
	defer slotHook.mu.Unlock()
	assert.Empty(t, slotHook.violations)
}

func TestFinalChargeWalletWithStaleLowRedisBalance(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			server, user, _ := setupQuotaCache(t)
			common.BatchUpdateEnabled = batch
			_, err := PreConsumeUserQuota(user.Id, 2000)
			require.NoError(t, err)
			// An old cache copy misses a credit. The ledger has 9,000
			// available, including the effect of the existing reservation.
			server.HSet(getUserCacheKey(user.Id), "Quota", "0")
			charged, err := DeductUserQuotaCappedAtOverdraft(user.Id, 20000, 500)
			require.NoError(t, err)
			assert.Equal(t, 9500, charged)
			remaining, err := GetUserQuota(user.Id, false)
			require.NoError(t, err)
			assert.Equal(t, -500, remaining)
			FlushBatchUpdate()
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, -500, user.Quota)
			assert.Zero(t, user.BatchReserved)
		})
	}
}

func TestFinalChargeExhaustedTokenRecoveryAndBatchDeleteDirtyFallback(t *testing.T) {
	t.Run("exhausted_token_topup_and_validation_recover_under_redis", func(t *testing.T) {
		_, u, token := setupQuotaCache(t)
		common.BatchUpdateEnabled = false

		// Case 1: Exhausted token topped up via UpdateWithQuota recovers to Enabled and reserves under Redis.
		require.NoError(t, DB.Model(&token).Updates(map[string]any{
			"status":       common.TokenStatusExhausted,
			"remain_quota": 0,
		}).Error)
		require.NoError(t, invalidateTokenCache(token.Id, token.Key))

		editable, err := GetTokenByIds(token.Id, u.Id)
		require.NoError(t, err)
		newRemain := 50000
		require.NoError(t, editable.UpdateWithQuota(&newRemain))
		assert.Equal(t, common.TokenStatusEnabled, editable.Status)

		validated, err := ValidateUserToken(token.Key)
		require.NoError(t, err)
		assert.Equal(t, common.TokenStatusEnabled, validated.Status)

		rem, err := PreConsumeTokenRemainQuota(token.Id, token.Key, 2000, false)
		require.NoError(t, err)
		assert.Equal(t, 48000, rem)

		// Case 2: Token marked Exhausted in DB while already holding positive RemainQuota auto-recovers in ValidateUserToken.
		require.NoError(t, DB.Model(&token).Update("status", common.TokenStatusExhausted).Error)
		require.NoError(t, invalidateTokenCache(token.Id, token.Key))

		validated, err = ValidateUserToken(token.Key)
		require.NoError(t, err)
		assert.Equal(t, common.TokenStatusEnabled, validated.Status)

		rem, err = PreConsumeTokenRemainQuota(token.Id, token.Key, 3000, false)
		require.NoError(t, err)
		assert.Equal(t, 45000, rem)
	})

	t.Run("batch_delete_tokens_marks_dirty_on_redis_outage", func(t *testing.T) {
		server, u, token := setupQuotaCache(t)
		common.BatchUpdateEnabled = false
		tokenRedisKey := "token:" + common.GenerateHMAC(token.Key)

		// Populate and mutate the cached token (_epoch="mutated").
		_, err := PreConsumeTokenRemainQuota(token.Id, token.Key, 1000, false)
		require.NoError(t, err)
		require.True(t, server.Exists(tokenRedisKey))

		server.SetError("ERR transient redis outage")
		deleted, err := BatchDeleteTokens([]int{token.Id}, u.Id)
		require.NoError(t, err)
		assert.Equal(t, 1, deleted)
		server.SetError("")

		_, err = ValidateUserToken(token.Key)
		require.ErrorIs(t, err, ErrTokenInvalid)
		assert.False(t, server.Exists(tokenRedisKey))
	})
}
