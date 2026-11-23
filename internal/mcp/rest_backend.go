package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/rag"
)

// Searcher abstracts the knowledge index.
type Searcher interface {
	Search(ctx context.Context, query, kind string, k int) ([]rag.Hit, error)
}

// StoreSearcher adapts rag.Store to Searcher using hybrid retrieval.
type StoreSearcher struct{ S *rag.Store }

func (s StoreSearcher) Search(ctx context.Context, q, kind string, k int) ([]rag.Hit, error) {
	return s.S.Search(ctx, q, kind, k, rag.ModeHybrid)
}

func knowledgeResult(hits []rag.Hit) any {
	type h struct {
		ID      string  `json:"id"`
		Kind    string  `json:"kind"`
		Title   string  `json:"title"`
		Content string  `json:"content"`
		Sim     float64 `json:"vector_similarity"`
	}
	out := make([]h, 0, len(hits))
	for _, x := range hits {
		out = append(out, h{x.ID, x.Kind, x.Title, truncate(x.Content, 1200), round2(x.VectorSim)})
	}
	return map[string]any{"results": out}
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

// RESTBackend serves tools from the control-plane API using a low-privilege
// token (role "agent": read everything, propose actions, never approve).
type RESTBackend struct {
	Base  string
	Token string
	KB    Searcher
	HTTP  *http.Client
}

func NewRESTBackend(base, token string, kb Searcher) *RESTBackend {
	return &RESTBackend{Base: base, Token: token, KB: kb, HTTP: &http.Client{Timeout: 10 * time.Second}}
}

func (r *RESTBackend) do(ctx context.Context, method, path string, q url.Values, body any) (any, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	u := r.Base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("control plane unreachable: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var out any
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 300 {
		msg := string(raw)
		if m, ok := out.(map[string]any); ok {
			if e, ok := m["error"].(string); ok {
				msg = e
			}
		}
		return nil, fmt.Errorf("%s (HTTP %d)", msg, resp.StatusCode)
	}
	return out, nil
}

func (r *RESTBackend) FleetSummary(ctx context.Context) (any, error) {
	return r.do(ctx, "GET", "/api/v1/fleet/summary", nil, nil)
}

func (r *RESTBackend) ListVehicles(ctx context.Context, q VehicleQuery) (any, error) {
	// The API filters on status; battery range is applied here on the page.
	v := url.Values{"limit": {"5000"}}
	if q.Status != "" {
		v.Set("status", q.Status)
	}
	res, err := r.do(ctx, "GET", "/api/v1/vehicles", v, nil)
	if err != nil {
		return nil, err
	}
	return filterVehicles(res, q), nil
}

func (r *RESTBackend) GetVehicle(ctx context.Context, id string) (any, error) {
	return r.do(ctx, "GET", "/api/v1/vehicles/"+url.PathEscape(id), nil, nil)
}

func (r *RESTBackend) TelemetryHistory(ctx context.Context, id string, limit int) (any, error) {
	return r.do(ctx, "GET", "/api/v1/vehicles/"+url.PathEscape(id)+"/telemetry", url.Values{"limit": {strconv.Itoa(limit)}}, nil)
}

func (r *RESTBackend) TripHistory(ctx context.Context, vehicleID, status string, limit int) (any, error) {
	v := url.Values{"limit": {strconv.Itoa(limit)}}
	if vehicleID != "" {
		return r.do(ctx, "GET", "/api/v1/vehicles/"+url.PathEscape(vehicleID)+"/trips", v, nil)
	}
	if status != "" {
		v.Set("status", status)
	}
	return r.do(ctx, "GET", "/api/v1/trips", v, nil)
}

func (r *RESTBackend) ListIncidents(ctx context.Context, q IncidentQuery) (any, error) {
	v := url.Values{"limit": {strconv.Itoa(q.Limit)}}
	set := func(k, s string) {
		if s != "" {
			v.Set(k, s)
		}
	}
	set("status", q.Status)
	set("kind", q.Kind)
	set("vehicle_id", q.VehicleID)
	if q.SinceMinutes > 0 {
		v.Set("since_minutes", strconv.Itoa(q.SinceMinutes))
	}
	if q.MinSeverity > 0 {
		v.Set("min_severity", strconv.Itoa(q.MinSeverity))
	}
	return r.do(ctx, "GET", "/api/v1/incidents", v, nil)
}

func (r *RESTBackend) GetIncident(ctx context.Context, id string) (any, error) {
	return r.do(ctx, "GET", "/api/v1/incidents/"+url.PathEscape(id), nil, nil)
}

func (r *RESTBackend) BatteryHealth(ctx context.Context, vehicleID string, topN int) (any, error) {
	if vehicleID != "" {
		res, err := r.do(ctx, "GET", "/api/v1/vehicles/"+url.PathEscape(vehicleID), nil, nil)
		if err != nil {
			return nil, err
		}
		if m, ok := res.(map[string]any); ok {
			return map[string]any{"battery_health": m["battery_health"],
				"model_expected_drain_pct_per_km": 0.30}, nil
		}
		return res, nil
	}
	return r.do(ctx, "GET", "/api/v1/battery/worst", url.Values{"limit": {strconv.Itoa(topN)}}, nil)
}

func (r *RESTBackend) PipelineHealth(ctx context.Context) (any, error) {
	return r.do(ctx, "GET", "/api/v1/system", nil, nil)
}

func (r *RESTBackend) IncidentStats(ctx context.Context, since int) (any, error) {
	return r.do(ctx, "GET", "/api/v1/stats/incidents", url.Values{"since_minutes": {strconv.Itoa(since)}}, nil)
}

func (r *RESTBackend) SearchKnowledge(ctx context.Context, query, kind string, k int) (any, error) {
	if r.KB == nil {
		return nil, fmt.Errorf("knowledge base not configured")
	}
	hits, err := r.KB.Search(ctx, query, kind, k)
	if err != nil {
		return nil, err
	}
	return knowledgeResult(hits), nil
}

func (r *RESTBackend) ProposeAction(ctx context.Context, vehicleID, action, reason string, params map[string]any) (any, error) {
	return r.do(ctx, "POST", "/api/v1/actions", nil, map[string]any{
		"vehicle_id": vehicleID, "action": action, "reason": reason, "params": params})
}

// filterVehicles applies the battery range and limit to an API vehicle list.
func filterVehicles(res any, q VehicleQuery) any {
	m, ok := res.(map[string]any)
	if !ok {
		return res
	}
	list, _ := m["vehicles"].([]any)
	var out []any
	for _, e := range list {
		v, _ := e.(map[string]any)
		if q.HasBatteryFilter {
			b, _ := v["battery_pct"].(float64)
			if b < q.MinBattery || b > q.MaxBattery {
				continue
			}
		}
		out = append(out, e)
	}
	total := len(out)
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return map[string]any{"vehicles": out, "matching": total, "returned": len(out)}
}
