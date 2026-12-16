package common

import (
	"context"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQuotaClusterConnection(t *testing.T) {
	seed := miniredis.RunT(t)
	original, enabled := RDB, RedisEnabled
	t.Setenv("REDIS_CLUSTER_ENABLED", "true")
	t.Setenv("SYNC_FREQUENCY", "60")
	t.Setenv("REDIS_CONN_STRING", "redis://"+seed.Addr()+"/1")
	require.Error(t, InitRedisClient())
	t.Setenv("REDIS_CONN_STRING", "redis://"+seed.Addr()+"/0")
	require.NoError(t, InitRedisClient())
	t.Cleanup(func() {
		client := RDB
		RDB, RedisEnabled = original, enabled
		require.NoError(t, client.Close())
	})
	require.NoError(t, RedisSet("user:preferences", "saved", 0))
	value, err := seed.Get("user:preferences")
	require.NoError(t, err)
	assert.Equal(t, "saved", value)
}

func TestQuotaClusterStandardDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name, primary string
	}{
		{"ignore unannounced replica", "127.0.0.1"},
		{"reject unroutable primary", "?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seed := miniredis.RunT(t)
			seed.Server().SetPreHook(func(c *server.Peer, cmd string, args ...string) bool {
				if !strings.EqualFold(cmd, "CLUSTER") || len(args) != 1 || !strings.EqualFold(args[0], "slots") {
					return false
				}
				c.WriteLen(1)
				c.WriteLen(5)
				c.WriteInt(0)
				c.WriteInt(16383)
				for i, host := range []string{tc.primary, "?", "127.0.0.2"} {
					c.WriteLen(3)
					c.WriteBulk(host)
					c.WriteInt(7000 + i)
					c.WriteBulk(host)
				}
				return true
			})
			client := newRedisClusterNode(&redis.Options{Addr: seed.Addr()})
			t.Cleanup(func() { require.NoError(t, client.Close()) })
			slots, err := client.ClusterSlots(t.Context()).Result()
			if tc.primary == "?" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, slots, 1)
			require.Len(t, slots[0].Nodes, 2)
			assert.Equal(t, "127.0.0.1:7000", slots[0].Nodes[0].Addr)
			assert.Equal(t, "127.0.0.2:7002", slots[0].Nodes[1].Addr)
		})
	}
}

func TestQuotaClusterExtendedDiscovery(t *testing.T) {
	first, second := miniredis.RunT(t), miniredis.RunT(t)
	for _, node := range []*miniredis.Miniredis{first, second} {
		node.Server().SetPreHook(func(c *server.Peer, cmd string, args ...string) bool {
			switch {
			case strings.EqualFold(cmd, "CLUSTER") && len(args) == 1 && strings.EqualFold(args[0], "slots"):
				c.WriteLen(2)
				for i, primary := range []*miniredis.Miniredis{first, second} {
					c.WriteLen(4)
					c.WriteInt(i * 8192)
					c.WriteInt((i+1)*8192 - 1)
					c.WriteLen(4)
					c.WriteBulk(primary.Server().Addr().IP.String())
					c.WriteInt(primary.Server().Addr().Port)
					c.WriteBulk(primary.Addr())
					c.WriteLen(0)
					// Handshake or unannounced replica must not break primary discovery.
					c.WriteLen(4)
					c.WriteBulk("?")
					c.WriteInt(0)
					c.WriteBulk("replica-handshake")
					c.WriteLen(0)
				}
				return true
			case strings.EqualFold(cmd, "COMMAND"):
				c.WriteLen(1)
				c.WriteLen(10)
				c.WriteBulk("set")
				c.WriteInt(-3)
				c.WriteStrings([]string{"write"})
				c.WriteInt(1)
				c.WriteInt(1)
				c.WriteInt(1)
				for range 4 {
					c.WriteLen(0)
				}
				return true
			}
			return false
		})
	}
	client := redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{first.Addr()}, NewClient: newRedisClusterNode})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	for _, key := range []string{"user:1", "user:2"} {
		require.NoError(t, client.Set(t.Context(), key, "routed", 0).Err())
	}
	assert.True(t, first.Exists("user:2"))
	assert.True(t, second.Exists("user:1"))
	assert.False(t, first.Exists("user:1"))
	assert.False(t, second.Exists("user:2"))
}

func TestQuotaClusterPurgeAndReservations(t *testing.T) {
	first, second := miniredis.RunT(t), miniredis.RunT(t)
	client := redis.NewClusterClient(&redis.ClusterOptions{
		Addrs: []string{first.Addr(), second.Addr()},
		ClusterSlots: func(context.Context) ([]redis.ClusterSlot, error) {
			return []redis.ClusterSlot{
				{Start: 0, End: 8191, Nodes: []redis.ClusterNode{{Addr: first.Addr()}}},
				{Start: 8192, End: 16383, Nodes: []redis.ClusterNode{{Addr: second.Addr()}}},
			}, nil
		},
	})
	original, enabled, seconds := RDB, RedisEnabled, SyncFrequency
	RDB, RedisEnabled, SyncFrequency = client, true, 60
	t.Cleanup(func() {
		ResetQuotaSequenceGeneration()
		RDB, RedisEnabled, SyncFrequency = original, enabled, seconds
		require.NoError(t, client.Close())
	})
	// Each key and its staging hash must reach the same primary. Both
	// primaries have a pending publication and a live balance during purge.
	snapshot := &struct{ Quota int }{Quota: 11000}
	for _, key := range []string{"user:1", "user:2"} {
		fill := BeginQuotaCacheFill(key)
		require.NotNil(t, fill)
		fill.Publish(snapshot, 0, 0, nil, "Quota")
		status, remain, err := RedisAtomicDecrHashQuota(key, "Quota", 9000, true, "", "", "")
		require.NoError(t, err)
		require.Equal(t, RedisQuotaDeductOK, status)
		assert.EqualValues(t, 2000, remain)
	}
	require.Equal(t, "2000", first.HGet("user:2", "Quota"))
	require.Equal(t, "2000", second.HGet("user:1", "Quota"))
	a, b := BeginQuotaCacheFill("token:one"), BeginQuotaCacheFill("token:two")
	require.NotNil(t, a)
	require.NotNil(t, b)
	require.NoError(t, first.Set("user:preferences", "saved"))
	second.HSet("token:other", "owner", "unrelated")
	require.NoError(t, RedisPurgeQuotaCaches())
	a.Publish(snapshot, 0, 0, nil, "Quota")
	b.Publish(snapshot, 0, 0, nil, "Quota")
	for _, node := range []*miniredis.Miniredis{first, second} {
		for _, key := range []string{"user:1", "user:2", "token:one", "token:two"} {
			assert.False(t, node.Exists(key), key)
			assert.False(t, node.Exists(quotaFillTicket(key)), key)
		}
	}
	assert.True(t, first.Exists("user:preferences"))
	assert.Equal(t, "unrelated", second.HGet("token:other", "owner"))
}
