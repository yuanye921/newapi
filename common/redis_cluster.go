package common

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"

	"github.com/go-redis/redis/v8"
)

// go-redis/v8's typed discovery commands reject extended array lengths.
// On that specific decoding failure read the routing fields from a generic
// RESP reply. Never retry account writes or mask a network/server error.
func newRedisClusterNode(opt *redis.Options) *redis.Client {
	node := redis.NewClient(opt)
	node.AddHook(clusterMetadata{node})
	return node
}

type clusterMetadata struct{ node *redis.Client }

func (clusterMetadata) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (clusterMetadata) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (clusterMetadata) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func (h clusterMetadata) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	switch c := cmd.(type) {
	case *redis.ClusterSlotsCmd:
		if c.Err() != nil && !strings.Contains(c.Err().Error(), "elements in cluster info address") {
			return nil
		}
		host, _, err := net.SplitHostPort(h.node.Options().Addr)
		if err != nil {
			return err
		}
		if c.Err() == nil {
			return validateRedisRoutingSlots(c.Val(), host)
		}
		rows, err := h.node.Do(ctx, "CLUSTER", "SLOTS").Slice()
		if err != nil {
			return err
		}
		slots, err := redisRoutingSlots(rows, host)
		if err != nil {
			return err
		}
		c.SetVal(slots)
		c.SetErr(nil)
	case *redis.CommandsInfoCmd:
		if c.Err() == nil || !strings.Contains(c.Err().Error(), "elements in COMMAND reply") {
			return nil
		}
		rows, err := h.node.Do(ctx, "COMMAND").Slice()
		if err != nil {
			return err
		}
		// Routing uses the first key. Reads stay on primaries, just like writes.
		info := make(map[string]*redis.CommandInfo, len(rows))
		for _, row := range rows {
			entry, _ := row.([]any)
			if len(entry) < 6 {
				return errors.New("invalid Redis command metadata")
			}
			name, _ := entry[0].(string)
			first, ok := entry[3].(int64)
			if name == "" || !ok || first < 0 || first > 127 {
				return errors.New("invalid Redis command key position")
			}
			info[name] = &redis.CommandInfo{Name: name, FirstKeyPos: int8(first)}
		}
		c.SetVal(info)
		c.SetErr(nil)
	}
	return nil
}

func redisRoutingSlots(rows []any, origin string) ([]redis.ClusterSlot, error) {
	slots := make([]redis.ClusterSlot, 0, len(rows))
	for _, row := range rows {
		entry, _ := row.([]any)
		if len(entry) < 3 {
			return nil, errors.New("missing Redis slot primary")
		}
		start, startOK := entry[0].(int64)
		end, endOK := entry[1].(int64)
		if !startOK || !endOK || start < 0 || end < start || end >= 16384 {
			return nil, errors.New("invalid Redis slot range")
		}
		slot := redis.ClusterSlot{Start: int(start), End: int(end)}
		for i, raw := range entry[2:] {
			fields, _ := raw.([]any)
			if len(fields) < 2 {
				if i > 0 {
					continue
				}
				return nil, errors.New("incomplete Redis node address")
			}
			host, hostOK := fields[0].(string)
			port, portOK := fields[1].(int64)
			if (!hostOK && fields[0] != nil) || !portOK {
				if i > 0 {
					continue
				}
				return nil, errors.New("invalid Redis node address")
			}
			node := redis.ClusterNode{Addr: net.JoinHostPort(host, strconv.FormatInt(port, 10))}
			if len(fields) >= 3 {
				node.ID, _ = fields[2].(string)
			}
			slot.Nodes = append(slot.Nodes, node)
		}
		slots = append(slots, slot)
	}
	if err := validateRedisRoutingSlots(slots, origin); err != nil {
		return nil, err
	}
	return slots, nil
}

// Both legacy and extended replies can include replicas still handshaking.
// A missing primary must never cause a replica to be promoted by filtering.
func validateRedisRoutingSlots(slots []redis.ClusterSlot, origin string) error {
	if len(slots) == 0 {
		return errors.New("Redis cluster returned no slots")
	}
	for i := range slots {
		slot := &slots[i]
		if slot.Start < 0 || slot.End < slot.Start || slot.End >= 16384 {
			return errors.New("invalid Redis slot range")
		}
		if len(slot.Nodes) == 0 {
			return errors.New("missing Redis slot primary")
		}
		nodes := slot.Nodes[:0]
		for j, node := range slot.Nodes {
			host, port, err := net.SplitHostPort(node.Addr)
			number, portErr := strconv.ParseUint(port, 10, 16)
			if err == nil && host == "" && j == 0 {
				host = origin
				node.Addr = net.JoinHostPort(host, port)
			}
			if err != nil || host == "" || host == "?" || portErr != nil || number == 0 {
				if j == 0 {
					return errors.New("invalid Redis node address")
				}
				continue
			}
			nodes = append(nodes, node)
		}
		slot.Nodes = nodes
	}
	return nil
}
