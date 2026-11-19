// Package events defines the wire schema for everything that flows through
// Kafka: telemetry, trip lifecycle, incidents and dispatch commands.
//
// Every message is wrapped in an Envelope that carries a schema version, so
// producers and consumers can be upgraded independently. Decoders upcast old
// versions to the current in-memory shape.
package events

import "time"

// Topic names.
const (
	TopicTelemetry = "fleet.telemetry"
	TopicTrips     = "fleet.trips"
	TopicIncidents = "fleet.incidents"
	TopicCommands  = "fleet.commands"
	TopicDLQ       = "fleet.telemetry.dlq"
)

// Type identifies the payload carried by an Envelope.
type Type string

const (
	TypeTelemetry Type = "telemetry"
	TypeTrip      Type = "trip"
	TypeIncident  Type = "incident"
	TypeCommand   Type = "command"
)

// Current schema versions per type.
const (
	TelemetryVersion = 2
	TripVersion      = 1
	IncidentVersion  = 1
	CommandVersion   = 1
)

// VehicleStatus is the operational state reported by a vehicle.
type VehicleStatus uint8

const (
	StatusIdle    VehicleStatus = iota
	StatusEnRoute               // driving to pickup
	StatusOnTrip                // passenger on board
	StatusCharging
	StatusFault
	StatusOffline // only ever synthesised by the platform, never sent by a vehicle
)

func (s VehicleStatus) String() string {
	switch s {
	case StatusIdle:
		return "idle"
	case StatusEnRoute:
		return "en_route"
	case StatusOnTrip:
		return "on_trip"
	case StatusCharging:
		return "charging"
	case StatusFault:
		return "fault"
	case StatusOffline:
		return "offline"
	}
	return "unknown"
}

// ParseStatus is the inverse of VehicleStatus.String.
func ParseStatus(s string) VehicleStatus {
	for i := StatusIdle; i <= StatusOffline; i++ {
		if i.String() == s {
			return i
		}
	}
	return StatusIdle
}

// Telemetry is one vehicle sample (current schema, v2).
//
// v1 lacked MotorTempC and Diag; v1 carried speed in mph. Decoders upcast.
type Telemetry struct {
	VehicleID  string        `json:"vehicle_id"`
	Seq        uint64        `json:"seq"` // per-vehicle monotonically increasing; used for idempotency
	TS         time.Time     `json:"ts"`  // vehicle clock at sample time
	Lat        float64       `json:"lat"`
	Lon        float64       `json:"lon"`
	SpeedKph   float32       `json:"speed_kph"`
	HeadingDeg float32       `json:"heading_deg"`
	BatteryPct float32       `json:"battery_pct"`
	BatteryV   float32       `json:"battery_v"`
	MotorTempC float32       `json:"motor_temp_c"`
	Status     VehicleStatus `json:"status"`
	TripID     string        `json:"trip_id,omitempty"`
	Diag       []DiagCode    `json:"diag,omitempty"`
}

// DiagCode is a diagnostic event raised by the vehicle's onboard systems.
type DiagCode struct {
	Code     string `json:"code"` // e.g. "LIDAR_DEGRADED"
	Severity uint8  `json:"sev"`  // 1 info, 2 warn, 3 critical
}

// TripEvent records trip lifecycle transitions.
type TripEvent struct {
	TripID    string    `json:"trip_id"`
	VehicleID string    `json:"vehicle_id"`
	Kind      string    `json:"kind"` // assigned | pickup | dropoff | cancelled
	TS        time.Time `json:"ts"`
	Lat       float64   `json:"lat"`
	Lon       float64   `json:"lon"`
	DistanceM float64   `json:"distance_m,omitempty"`
}

// Incident is an anomaly raised by the processor.
type Incident struct {
	ID         string         `json:"id"`
	VehicleID  string         `json:"vehicle_id"`
	Kind       string         `json:"kind"` // see anomaly.Kind*
	Severity   uint8          `json:"severity"`
	DetectedAt time.Time      `json:"detected_at"`
	Summary    string         `json:"summary"`
	Evidence   map[string]any `json:"evidence,omitempty"`
	Resolved   bool           `json:"resolved,omitempty"` // condition cleared; closes the open incident of this kind
}

// Command is sent from the control plane to a vehicle (via the simulator).
type Command struct {
	ID        string    `json:"id"`
	VehicleID string    `json:"vehicle_id"`
	Kind      string    `json:"kind"` // assign_trip | return_to_depot | force_charge | resume
	TripID    string    `json:"trip_id,omitempty"`
	PickupLat float64   `json:"pickup_lat,omitempty"`
	PickupLon float64   `json:"pickup_lon,omitempty"`
	DropLat   float64   `json:"drop_lat,omitempty"`
	DropLon   float64   `json:"drop_lon,omitempty"`
	IssuedAt  time.Time `json:"issued_at"`
}
