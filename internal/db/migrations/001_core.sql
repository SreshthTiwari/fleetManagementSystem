-- Core operational tables.

CREATE TABLE trips (
    id            TEXT PRIMARY KEY,
    vehicle_id    TEXT,
    status        TEXT NOT NULL CHECK (status IN ('assigned','picked_up','completed','cancelled','failed')),
    pickup_lat    DOUBLE PRECISION NOT NULL,
    pickup_lon    DOUBLE PRECISION NOT NULL,
    drop_lat      DOUBLE PRECISION NOT NULL,
    drop_lon      DOUBLE PRECISION NOT NULL,
    eta_pickup_s  REAL,
    score         REAL,
    requested_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    assigned_at   TIMESTAMPTZ,
    picked_up_at  TIMESTAMPTZ,
    completed_at  TIMESTAMPTZ,
    distance_m    DOUBLE PRECISION,
    idempotency_key TEXT UNIQUE
);
CREATE INDEX trips_vehicle_idx ON trips (vehicle_id, requested_at DESC);
CREATE INDEX trips_status_idx ON trips (status);

-- The database is the last line of defence against double assignment: even if
-- two API instances race past every in-memory and Redis check, only one trip
-- per vehicle may be active at a time.
CREATE UNIQUE INDEX one_active_trip_per_vehicle
    ON trips (vehicle_id) WHERE status IN ('assigned', 'picked_up');

CREATE TABLE incidents (
    id          TEXT PRIMARY KEY,           -- deterministic: replays are idempotent
    vehicle_id  TEXT NOT NULL,
    kind        TEXT NOT NULL,
    severity    SMALLINT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved','acknowledged')),
    detected_at TIMESTAMPTZ NOT NULL,
    resolved_at TIMESTAMPTZ,
    summary     TEXT NOT NULL,
    evidence    JSONB NOT NULL DEFAULT '{}'
);
CREATE INDEX incidents_vehicle_idx ON incidents (vehicle_id, detected_at DESC);
CREATE INDEX incidents_open_idx ON incidents (kind) WHERE status = 'open';
CREATE INDEX incidents_time_idx ON incidents (detected_at DESC);

-- Downsampled telemetry history (the full stream lives in Kafka).
CREATE TABLE telemetry_samples (
    vehicle_id  TEXT NOT NULL,
    seq         BIGINT NOT NULL,
    ts          TIMESTAMPTZ NOT NULL,
    lat         DOUBLE PRECISION NOT NULL,
    lon         DOUBLE PRECISION NOT NULL,
    speed_kph   REAL NOT NULL,
    battery_pct REAL NOT NULL,
    motor_temp_c REAL,
    status      TEXT NOT NULL,
    PRIMARY KEY (vehicle_id, seq)
);
CREATE INDEX telemetry_samples_ts_idx ON telemetry_samples (vehicle_id, ts DESC);

CREATE TABLE battery_health (
    vehicle_id        TEXT PRIMARY KEY,
    drain_pct_per_km  REAL NOT NULL,  -- EWMA of measured drain
    windows           INTEGER NOT NULL DEFAULT 1,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
