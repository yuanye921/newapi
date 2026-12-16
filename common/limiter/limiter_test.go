package limiter

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedisLimiterClusterSurvivesShardScriptFlush(t *testing.T) {
	first, second := miniredis.RunT(t), miniredis.RunT(t)
	now := time.Unix(1750000000, 0)
	first.SetTime(now)
	second.SetTime(now)
	cluster := redis.NewClusterClient(&redis.ClusterOptions{
		Addrs: []string{first.Addr(), second.Addr()},
		ClusterSlots: func(context.Context) ([]redis.ClusterSlot, error) {
			return []redis.ClusterSlot{
				{Start: 0, End: 8191, Nodes: []redis.ClusterNode{{Addr: first.Addr()}}},
				{Start: 8192, End: 16383, Nodes: []redis.ClusterNode{{Addr: second.Addr()}}},
			}, nil
		},
	})
	t.Cleanup(func() { require.NoError(t, cluster.Close()) })

	ctx := context.Background()
	rl := New(ctx, cluster)

	// Warm both shards, then flush script cache on shard #2 to simulate shard restart/failover.
	for i := 1; i <= 6; i++ {
		allowed, err := rl.Allow(ctx, "rateLimit:"+strconv.Itoa(i), WithCapacity(10), WithRate(5), WithRequested(5))
		require.NoError(t, err)
		assert.True(t, allowed)
	}

	secondClient := redis.NewClient(&redis.Options{Addr: second.Addr()})
	require.NotEmpty(t, first.Keys())
	require.NotEmpty(t, second.Keys())
	t.Cleanup(func() { require.NoError(t, secondClient.Close()) })
	require.NoError(t, secondClient.ScriptFlush(ctx).Err())

	for i := 1; i <= 6; i++ {
		key := "rateLimit:" + strconv.Itoa(i)
		allowed, err := rl.Allow(ctx, key, WithCapacity(10), WithRate(5), WithRequested(5))
		require.NoError(t, err)
		assert.True(t, allowed)

		// Bucket capacity (10) is now exhausted after two requests of cost 5.
		allowed, err = rl.Allow(ctx, key, WithCapacity(10), WithRate(5), WithRequested(5))
		require.NoError(t, err)
		assert.False(t, allowed)
	}
	first.SetTime(now.Add(time.Second))
	second.SetTime(now.Add(time.Second))
	for i := 1; i <= 6; i++ {
		key := "rateLimit:" + strconv.Itoa(i)
		allowed, err := rl.Allow(ctx, key, WithCapacity(10), WithRate(5), WithRequested(5))
		require.NoError(t, err)
		assert.True(t, allowed)
		allowed, err = rl.Allow(ctx, key, WithCapacity(10), WithRate(5), WithRequested(1))
		require.NoError(t, err)
		assert.False(t, allowed)
	}
}
