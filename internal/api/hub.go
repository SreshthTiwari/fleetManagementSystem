package api

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/fleet"
)

// Hub fans messages out to WebSocket clients. Each client has a bounded
// outbound queue; a client that cannot keep up is disconnected rather than
// allowed to stall the broadcaster or consume unbounded memory.
type Hub struct {
	mu      sync.RWMutex
	clients map[*client]struct{}
	Slow    atomic.Uint64 // clients dropped for being too slow

	incMu   sync.Mutex
	incSubs map[chan events.Incident]struct{}
}

type client struct {
	send chan []byte
}

func NewHub() *Hub {
	return &Hub{clients: map[*client]struct{}{}, incSubs: map[chan events.Incident]struct{}{}}
}

func (h *Hub) Count() int { h.mu.RLock(); defer h.mu.RUnlock(); return len(h.clients) }

// Broadcast queues msg for all clients without blocking.
func (h *Hub) Broadcast(msg []byte) {
	h.mu.RLock()
	var slow []*client
	for c := range h.clients {
		select {
		case c.send <- msg:
		default:
			slow = append(slow, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range slow {
		h.drop(c)
		h.Slow.Add(1)
	}
}

func (h *Hub) drop(c *client) {
	h.mu.Lock()
	if _, ok := h.clients[c]; ok {
		delete(h.clients, c)
		close(c.send)
	}
	h.mu.Unlock()
}

// Serve registers conn and pumps messages until it closes. snapshot is sent
// first so a new client has the full fleet before incremental updates.
func (h *Hub) Serve(ctx context.Context, conn *websocket.Conn, snapshot []byte) {
	c := &client{send: make(chan []byte, 128)}
	c.send <- snapshot
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	defer h.drop(c)
	conn.SetReadLimit(1 << 16)
	ctx = conn.CloseRead(ctx)
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "")
			return
		case m, ok := <-c.send:
			if !ok {
				conn.Close(websocket.StatusPolicyViolation, "client too slow")
				return
			}
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(wctx, websocket.MessageText, m)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// SubscribeIncidents returns a channel of incidents (used by gRPC streaming).
func (h *Hub) SubscribeIncidents() (<-chan events.Incident, func()) {
	ch := make(chan events.Incident, 256)
	h.incMu.Lock()
	h.incSubs[ch] = struct{}{}
	h.incMu.Unlock()
	return ch, func() {
		h.incMu.Lock()
		delete(h.incSubs, ch)
		h.incMu.Unlock()
	}
}

func (h *Hub) PublishIncident(in events.Incident) {
	h.incMu.Lock()
	for ch := range h.incSubs {
		select {
		case ch <- in:
		default: // slow subscriber loses events; REST remains the source of truth
		}
	}
	h.incMu.Unlock()
}

// ---- wire format -----------------------------------------------------------

type wsMsg struct {
	T string `json:"t"`
	D any    `json:"d"`
}

// compact encodes a vehicle as [id, lat, lon, status, battery, speed, heading]
// to keep full-fleet snapshots and deltas small.
func compact(s fleet.State) []any {
	st := int(s.Status)
	if !s.Online {
		st = int(events.StatusOffline)
	}
	return []any{s.ID, round5(s.Lat), round5(s.Lon), st, round1(float64(s.BatteryPct)),
		round1(float64(s.SpeedKph)), int(s.HeadingDeg)}
}

func round5(f float64) float64 { return float64(int64(f*1e5+0.5*sign(f))) / 1e5 }
func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }
func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}

func encodeVehicles(t string, states []fleet.State) []byte {
	d := make([][]any, len(states))
	for i, s := range states {
		d[i] = compact(s)
	}
	b, _ := json.Marshal(wsMsg{T: t, D: d})
	return b
}
