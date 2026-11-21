-- Operator / AI proposed state-changing actions. Nothing here executes until a
-- human with the operator role approves it.
CREATE TABLE pending_actions (
    id           TEXT PRIMARY KEY,
    vehicle_id   TEXT NOT NULL,
    action       TEXT NOT NULL CHECK (action IN ('force_charge','return_to_depot','resume','cancel_trip')),
    params       JSONB NOT NULL DEFAULT '{}',
    reason       TEXT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending','approved','rejected','executed','failed','expired')),
    requested_by TEXT NOT NULL,
    decided_by   TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    decided_at   TIMESTAMPTZ,
    result       TEXT
);
CREATE INDEX pending_actions_status_idx ON pending_actions (status, created_at DESC);

-- Append-only audit of every tool call and decision made by the AI assistant
-- and every approval decision made by a human.
CREATE TABLE audit_log (
    id        BIGSERIAL PRIMARY KEY,
    ts        TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor     TEXT NOT NULL,
    event     TEXT NOT NULL,
    detail    JSONB NOT NULL DEFAULT '{}'
);
CREATE INDEX audit_log_ts_idx ON audit_log (ts DESC);
