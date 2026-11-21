package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	apispec "github.com/SreshthTiwari/fleetManagementSystem/api"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/obs"
)

var mHTTP = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name: "fleet_http_request_seconds", Help: "REST latency by route and status class.",
	Buckets: prometheus.ExponentialBuckets(0.0005, 2, 14)}, []string{"route", "code"})

func init() { obs.Reg.MustRegister(mHTTP) }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// fail maps service errors to HTTP statuses.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBadRequest):
		writeErr(w, 400, err.Error())
	case errors.Is(err, ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		writeErr(w, 404, err.Error())
	case errors.Is(err, ErrNoVehicle):
		writeErr(w, 409, err.Error())
	case errors.Is(err, ErrConflict):
		writeErr(w, 409, err.Error())
	case errors.Is(err, ErrForbidden):
		writeErr(w, 403, err.Error())
	case errors.Is(err, ErrUnavailable):
		writeErr(w, 503, err.Error())
	default:
		writeErr(w, 500, "internal error")
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, 400, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func qint(r *http.Request, k string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(k)); err == nil && v >= 0 {
		return v
	}
	return def
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (s *statusRecorder) WriteHeader(c int)           { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Handler builds the REST + WebSocket router.
func (s *Service) Handler(auth *Auth, corsOrigin string) http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, h http.HandlerFunc, roles ...Role) {
		name := pattern
		mux.HandleFunc(pattern, auth.Require(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, code: 200}
			h(rec, r)
			mHTTP.WithLabelValues(name, strconv.Itoa(rec.code/100)+"xx").Observe(time.Since(start).Seconds())
		}, roles...))
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })

	route("GET /api/v1/fleet/summary", func(w http.ResponseWriter, r *http.Request) {
		sum := s.View.Summary()
		open, _ := db.ListIncidents(r.Context(), s.PG, db.IncidentFilter{Status: "open", Limit: 500})
		writeJSON(w, 200, map[string]any{"fleet": sum, "open_incidents": len(open)})
	}, anyRole...)

	route("GET /api/v1/vehicles", func(w http.ResponseWriter, r *http.Request) {
		list, total := s.View.List(r.URL.Query().Get("status"), qint(r, "limit", 100), qint(r, "offset", 0))
		writeJSON(w, 200, map[string]any{"vehicles": list, "total": total})
	}, anyRole...)

	route("GET /api/v1/vehicles/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, ok := s.View.Get(r.PathValue("id"))
		if !ok {
			writeErr(w, 404, "vehicle not found")
			return
		}
		health, _ := db.GetBatteryHealth(r.Context(), s.PG, st.ID)
		writeJSON(w, 200, map[string]any{"vehicle": st, "battery_health": health})
	}, anyRole...)

	route("GET /api/v1/vehicles/{id}/telemetry", func(w http.ResponseWriter, r *http.Request) {
		pts, err := db.TelemetryHistory(r.Context(), s.PG, r.PathValue("id"), qint(r, "limit", 100))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"samples": pts})
	}, anyRole...)

	route("GET /api/v1/vehicles/{id}/trips", func(w http.ResponseWriter, r *http.Request) {
		ts, err := db.ListTrips(r.Context(), s.PG, db.TripFilter{VehicleID: r.PathValue("id"), Limit: qint(r, "limit", 50)})
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"trips": ts})
	}, anyRole...)

	route("GET /api/v1/incidents", func(w http.ResponseWriter, r *http.Request) {
		f := db.IncidentFilter{Status: r.URL.Query().Get("status"), Kind: r.URL.Query().Get("kind"),
			VehicleID: r.URL.Query().Get("vehicle_id"), MinSeverity: qint(r, "min_severity", 0), Limit: qint(r, "limit", 50)}
		if m := qint(r, "since_minutes", 0); m > 0 {
			f.Since = time.Now().Add(-time.Duration(m) * time.Minute)
		}
		in, err := db.ListIncidents(r.Context(), s.PG, f)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"incidents": in})
	}, anyRole...)

	route("GET /api/v1/incidents/{id}", func(w http.ResponseWriter, r *http.Request) {
		in, err := db.GetIncident(r.Context(), s.PG, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, in)
	}, anyRole...)

	route("POST /api/v1/incidents/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		ok, err := db.AckIncident(r.Context(), s.PG, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		if !ok {
			writeErr(w, 409, "incident not open")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}, opsOnly...)

	route("GET /api/v1/trips", func(w http.ResponseWriter, r *http.Request) {
		ts, err := db.ListTrips(r.Context(), s.PG, db.TripFilter{Status: r.URL.Query().Get("status"), Limit: qint(r, "limit", 50)})
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"trips": ts})
	}, anyRole...)

	route("GET /api/v1/trips/{id}", func(w http.ResponseWriter, r *http.Request) {
		t, err := db.GetTrip(r.Context(), s.PG, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, t)
	}, anyRole...)

	route("POST /api/v1/trips", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PickupLat float64 `json:"pickup_lat"`
			PickupLon float64 `json:"pickup_lon"`
			DropLat   float64 `json:"drop_lat"`
			DropLon   float64 `json:"drop_lon"`
		}
		if !decode(w, r, &body) {
			return
		}
		t, err := s.RequestRide(r.Context(), RideRequest{body.PickupLat, body.PickupLon, body.DropLat, body.DropLon,
			r.Header.Get("Idempotency-Key")})
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 201, t)
	}, opsOnly...)

	route("POST /api/v1/trips/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.CancelTrip(r.Context(), r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, t)
	}, opsOnly...)

	route("GET /api/v1/actions", func(w http.ResponseWriter, r *http.Request) {
		s.ExpireActions(r.Context(), time.Hour)
		as, err := db.ListActions(r.Context(), s.PG, r.URL.Query().Get("status"), qint(r, "limit", 50))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"actions": as})
	}, anyRole...)

	route("POST /api/v1/actions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			VehicleID string         `json:"vehicle_id"`
			Action    string         `json:"action"`
			Reason    string         `json:"reason"`
			Params    map[string]any `json:"params"`
		}
		if !decode(w, r, &body) {
			return
		}
		a, err := s.ProposeAction(r.Context(), string(roleOf(r)), body.VehicleID, body.Action, body.Reason, body.Params)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 201, a)
	}, canAsk...)

	for _, verb := range []string{"approve", "reject"} {
		approve := verb == "approve"
		route("POST /api/v1/actions/{id}/"+verb, func(w http.ResponseWriter, r *http.Request) {
			a, err := s.DecideAction(r.Context(), string(roleOf(r)), r.PathValue("id"), approve)
			if err != nil {
				fail(w, err)
				return
			}
			writeJSON(w, 200, a)
		}, opsOnly...)
	}

	route("GET /api/v1/system", func(w http.ResponseWriter, r *http.Request) {
		sys, err := s.SystemStats(r.Context(), false)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, sys)
	}, anyRole...)

	route("GET /api/v1/battery/worst", func(w http.ResponseWriter, r *http.Request) {
		b, err := db.WorstBatteries(r.Context(), s.PG, qint(r, "limit", 10))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"vehicles": b})
	}, anyRole...)

	route("GET /api/v1/stats/incidents", func(w http.ResponseWriter, r *http.Request) {
		m := qint(r, "since_minutes", 60)
		c, err := db.IncidentCounts(r.Context(), s.PG, time.Now().Add(-time.Duration(m)*time.Minute))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"counts": c})
	}, anyRole...)

	route("GET /api/v1/stats/trips", func(w http.ResponseWriter, r *http.Request) {
		m := qint(r, "since_minutes", 60)
		t, err := db.TripSummary(r.Context(), s.PG, time.Now().Add(-time.Duration(m)*time.Minute))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, t)
	}, anyRole...)

	// WebSocket: authenticated with ?token= because browsers cannot set headers.
	mux.HandleFunc("GET /ws", auth.Require(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}, CompressionMode: websocket.CompressionContextTakeover})
		if err != nil {
			return
		}
		snap := encodeVehicles("snap", s.View.Snapshot())
		s.Hub.Serve(r.Context(), conn, snap)
	}, anyRole...))

	mux.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		w.Write(apispec.OpenAPI)
	})

	return cors(corsOrigin, mux)
}

func cors(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var _ = strings.TrimSpace
