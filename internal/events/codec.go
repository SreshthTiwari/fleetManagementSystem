package events

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// Content types written to the "ct" Kafka header.
const (
	CTJSON   = "json"
	CTBinary = "bin"
)

// Envelope is the JSON wire wrapper. Payload is decoded lazily so consumers can
// route on Type/Version before paying for a full decode.
type Envelope struct {
	Type    Type            `json:"type"`
	Version int             `json:"v"`
	Payload json.RawMessage `json:"p"`
}

var (
	ErrUnknownVersion = errors.New("events: unsupported schema version")
	ErrCorrupt        = errors.New("events: corrupt payload")
)

// EncodeJSON wraps v in an envelope. Telemetry is always written at the
// current version.
func EncodeJSON(t Type, version int, v any) ([]byte, error) {
	p, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Envelope{Type: t, Version: version, Payload: p})
}

// DecodeEnvelope parses only the envelope.
func DecodeEnvelope(b []byte) (Envelope, error) {
	var e Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		return e, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return e, nil
}

// telemetryV1 is the legacy shape: speed in mph, no motor temperature or
// diagnostics.
type telemetryV1 struct {
	VehicleID  string        `json:"vehicle_id"`
	Seq        uint64        `json:"seq"`
	TS         time.Time     `json:"ts"`
	Lat        float64       `json:"lat"`
	Lon        float64       `json:"lon"`
	SpeedMph   float32       `json:"speed_mph"`
	HeadingDeg float32       `json:"heading_deg"`
	BatteryPct float32       `json:"battery_pct"`
	BatteryV   float32       `json:"battery_v"`
	Status     VehicleStatus `json:"status"`
	TripID     string        `json:"trip_id,omitempty"`
}

// EncodeTelemetryV1 exists so tests (and the simulator's "legacy fleet" mode)
// can produce old-format messages to exercise schema evolution.
func EncodeTelemetryV1(t Telemetry) ([]byte, error) {
	return EncodeJSON(TypeTelemetry, 1, telemetryV1{
		VehicleID: t.VehicleID, Seq: t.Seq, TS: t.TS, Lat: t.Lat, Lon: t.Lon,
		SpeedMph: t.SpeedKph / 1.609344, HeadingDeg: t.HeadingDeg,
		BatteryPct: t.BatteryPct, BatteryV: t.BatteryV, Status: t.Status, TripID: t.TripID,
	})
}

// DecodeTelemetryJSON decodes a JSON telemetry message of any supported
// version into the current shape.
func DecodeTelemetryJSON(b []byte) (Telemetry, error) {
	env, err := DecodeEnvelope(b)
	if err != nil {
		return Telemetry{}, err
	}
	if env.Type != TypeTelemetry {
		return Telemetry{}, fmt.Errorf("%w: type %q is not telemetry", ErrCorrupt, env.Type)
	}
	var t Telemetry
	switch env.Version {
	case 1:
		var v1 telemetryV1
		if err := json.Unmarshal(env.Payload, &v1); err != nil {
			return t, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		t = Telemetry{
			VehicleID: v1.VehicleID, Seq: v1.Seq, TS: v1.TS, Lat: v1.Lat, Lon: v1.Lon,
			SpeedKph: v1.SpeedMph * 1.609344, HeadingDeg: v1.HeadingDeg,
			BatteryPct: v1.BatteryPct, BatteryV: v1.BatteryV, Status: v1.Status, TripID: v1.TripID,
			MotorTempC: float32(math.NaN()), // unknown: detectors must skip NaN
		}
	case 2:
		if err := json.Unmarshal(env.Payload, &t); err != nil {
			return t, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
	default:
		return t, fmt.Errorf("%w: telemetry v%d", ErrUnknownVersion, env.Version)
	}
	return t, t.Validate()
}

// Validate rejects structurally valid but semantically impossible samples
// (these are routed to the DLQ rather than poisoning state).
func (t *Telemetry) Validate() error {
	switch {
	case t.VehicleID == "":
		return fmt.Errorf("%w: empty vehicle_id", ErrCorrupt)
	case t.Lat < -90 || t.Lat > 90 || t.Lon < -180 || t.Lon > 180:
		return fmt.Errorf("%w: coordinates out of range", ErrCorrupt)
	case t.BatteryPct < 0 || t.BatteryPct > 100:
		return fmt.Errorf("%w: battery_pct %v", ErrCorrupt, t.BatteryPct)
	case t.SpeedKph < 0 || t.SpeedKph > 400:
		return fmt.Errorf("%w: speed_kph %v", ErrCorrupt, t.SpeedKph)
	}
	return nil
}

// ---- compact binary codec (v2 only) ---------------------------------------
//
// Layout (little endian):
//   magic 0xFE | ver u8 | seq u64 | ts_unix_nano i64 | lat f64 | lon f64 |
//   speed f32 | heading f32 | batt f32 | battV f32 | motorT f32 | status u8 |
//   idLen u8 | id | tripLen u8 | trip | ndiag u8 | (codeLen u8 | code | sev u8)*
//
// It exists as the optimised alternative benchmarked against JSON.

const binMagic = 0xFE

// AppendBinary appends the binary encoding of t to dst.
func (t *Telemetry) AppendBinary(dst []byte) []byte {
	dst = append(dst, binMagic, TelemetryVersion)
	dst = binary.LittleEndian.AppendUint64(dst, t.Seq)
	dst = binary.LittleEndian.AppendUint64(dst, uint64(t.TS.UnixNano()))
	dst = binary.LittleEndian.AppendUint64(dst, math.Float64bits(t.Lat))
	dst = binary.LittleEndian.AppendUint64(dst, math.Float64bits(t.Lon))
	for _, f := range [...]float32{t.SpeedKph, t.HeadingDeg, t.BatteryPct, t.BatteryV, t.MotorTempC} {
		dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(f))
	}
	dst = append(dst, byte(t.Status))
	dst = appendStr(dst, t.VehicleID)
	dst = appendStr(dst, t.TripID)
	dst = append(dst, byte(len(t.Diag)))
	for _, d := range t.Diag {
		dst = appendStr(dst, d.Code)
		dst = append(dst, d.Severity)
	}
	return dst
}

func appendStr(dst []byte, s string) []byte {
	if len(s) > 255 {
		s = s[:255]
	}
	dst = append(dst, byte(len(s)))
	return append(dst, s...)
}

// DecodeTelemetryBinary decodes the binary encoding.
func DecodeTelemetryBinary(b []byte) (Telemetry, error) {
	var t Telemetry
	if len(b) < 2+8*4+4*5+1 || b[0] != binMagic {
		return t, fmt.Errorf("%w: bad binary header", ErrCorrupt)
	}
	if b[1] != TelemetryVersion {
		return t, fmt.Errorf("%w: binary telemetry v%d", ErrUnknownVersion, b[1])
	}
	r := b[2:]
	u64 := func() uint64 { v := binary.LittleEndian.Uint64(r); r = r[8:]; return v }
	f32 := func() float32 { v := binary.LittleEndian.Uint32(r); r = r[4:]; return math.Float32frombits(v) }
	t.Seq = u64()
	t.TS = time.Unix(0, int64(u64())).UTC()
	t.Lat = math.Float64frombits(u64())
	t.Lon = math.Float64frombits(u64())
	t.SpeedKph, t.HeadingDeg, t.BatteryPct, t.BatteryV, t.MotorTempC = f32(), f32(), f32(), f32(), f32()
	t.Status = VehicleStatus(r[0])
	r = r[1:]
	var ok bool
	if t.VehicleID, r, ok = readStr(r); !ok {
		return t, fmt.Errorf("%w: truncated id", ErrCorrupt)
	}
	if t.TripID, r, ok = readStr(r); !ok {
		return t, fmt.Errorf("%w: truncated trip", ErrCorrupt)
	}
	if len(r) < 1 {
		return t, fmt.Errorf("%w: truncated diag", ErrCorrupt)
	}
	n := int(r[0])
	r = r[1:]
	for i := 0; i < n; i++ {
		var code string
		if code, r, ok = readStr(r); !ok || len(r) < 1 {
			return t, fmt.Errorf("%w: truncated diag", ErrCorrupt)
		}
		t.Diag = append(t.Diag, DiagCode{Code: code, Severity: r[0]})
		r = r[1:]
	}
	return t, t.Validate()
}

func readStr(b []byte) (string, []byte, bool) {
	if len(b) < 1 || len(b) < 1+int(b[0]) {
		return "", b, false
	}
	n := int(b[0])
	return string(b[1 : 1+n]), b[1+n:], true
}

// DecodeTelemetry dispatches on the content type header.
func DecodeTelemetry(contentType string, b []byte) (Telemetry, error) {
	if contentType == CTBinary {
		return DecodeTelemetryBinary(b)
	}
	return DecodeTelemetryJSON(b)
}
