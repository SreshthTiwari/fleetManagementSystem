// Package readmodel is the Redis-backed "latest state" view of the fleet. The
// stream processor writes it; the API, MCP server and dispatcher read it, and a
// restarted processor hydrates its dedupe state from it.
package readmodel

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/redis/go-redis/v9"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/fleet"
)

const (
	GeoKey    = "fleet:geo"
	vehPrefix = "veh:"
)

type Redis struct{ C *redis.Client }

func NewRedis(addr string) *Redis {
	return &Redis{C: redis.NewClient(&redis.Options{Addr: addr, PoolSize: 32})}
}

func (r *Redis) Ping(ctx context.Context) error { return r.C.Ping(ctx).Err() }
func (r *Redis) Close() error                   { return r.C.Close() }

// Write stores the latest state of each vehicle in one pipelined round trip.
func (r *Redis) Write(ctx context.Context, states []fleet.State) error {
	if len(states) == 0 {
		return nil
	}
	pipe := r.C.Pipeline()
	for i := range states {
		st := &states[i]
		b, err := json.Marshal(st)
		if err != nil {
			return err
		}
		pipe.Set(ctx, vehPrefix+st.ID, b, 0)
		pipe.GeoAdd(ctx, GeoKey, &redis.GeoLocation{Name: st.ID, Longitude: st.Lon, Latitude: st.Lat})
	}
	_, err := pipe.Exec(ctx)
	return err
}

// WriteOne is the unbatched baseline path: two round trips per sample.
func (r *Redis) WriteOne(ctx context.Context, st fleet.State) error {
	b, _ := json.Marshal(st)
	if err := r.C.Set(ctx, vehPrefix+st.ID, b, 0).Err(); err != nil {
		return err
	}
	return r.C.GeoAdd(ctx, GeoKey, &redis.GeoLocation{Name: st.ID, Longitude: st.Lon, Latitude: st.Lat}).Err()
}

// LoadMany fetches snapshots for ids; missing vehicles are omitted.
func (r *Redis) LoadMany(ctx context.Context, ids []string) ([]fleet.State, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = vehPrefix + id
	}
	vals, err := r.C.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	out := make([]fleet.State, 0, len(vals))
	for _, v := range vals {
		s, ok := v.(string)
		if !ok {
			continue
		}
		var st fleet.State
		if json.Unmarshal([]byte(s), &st) == nil {
			out = append(out, st)
		}
	}
	return out, nil
}

// Get returns one vehicle.
func (r *Redis) Get(ctx context.Context, id string) (fleet.State, bool, error) {
	s, err := r.C.Get(ctx, vehPrefix+id).Result()
	if err == redis.Nil {
		return fleet.State{}, false, nil
	}
	if err != nil {
		return fleet.State{}, false, err
	}
	var st fleet.State
	if err := json.Unmarshal([]byte(s), &st); err != nil {
		return st, false, fmt.Errorf("corrupt state for %s: %w", id, err)
	}
	return st, true, nil
}

// All returns every vehicle snapshot (index = members of the geo set).
func (r *Redis) All(ctx context.Context) ([]fleet.State, error) {
	ids, err := r.C.ZRange(ctx, GeoKey, 0, -1).Result()
	if err != nil {
		return nil, err
	}
	var out []fleet.State
	const chunk = 2000
	for i := 0; i < len(ids); i += chunk {
		j := min(i+chunk, len(ids))
		part, err := r.LoadMany(ctx, ids[i:j])
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}
