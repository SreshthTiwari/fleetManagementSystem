package events

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"
)

func sample() Telemetry {
	return Telemetry{
		VehicleID: "veh-000042", Seq: 99, TS: time.Unix(1700000000, 123456789).UTC(),
		Lat: 43.7044, Lon: -72.2887, SpeedKph: 48.5, HeadingDeg: 270, BatteryPct: 61.5,
		BatteryV: 395.2, MotorTempC: 71.25, Status: StatusOnTrip, TripID: "trip-7",
		Diag: []DiagCode{{"LIDAR_DEGRADED", 2}, {"BRAKE_PAD_WEAR", 1}},
	}
}

func TestJSONRoundTrip(t *testing.T) {
	in := sample()
	b, err := EncodeJSON(TypeTelemetry, TelemetryVersion, in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := DecodeTelemetryJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("mismatch:\n in=%+v\nout=%+v", in, out)
	}
}

func TestBinaryRoundTrip(t *testing.T) {
	in := sample()
	out, err := DecodeTelemetryBinary(in.AppendBinary(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("mismatch:\n in=%+v\nout=%+v", in, out)
	}
}

func TestBinaryTruncationNeverPanics(t *testing.T) {
	s := sample()
	full := s.AppendBinary(nil)
	for i := 0; i < len(full); i++ {
		if _, err := DecodeTelemetryBinary(full[:i]); err == nil {
			t.Fatalf("expected error for %d/%d bytes", i, len(full))
		}
	}
}

func TestSchemaUpcastV1(t *testing.T) {
	in := sample()
	b, err := EncodeTelemetryV1(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := DecodeTelemetryJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(float64(out.SpeedKph-in.SpeedKph)) > 0.01 {
		t.Fatalf("mph->kph upcast: got %v want %v", out.SpeedKph, in.SpeedKph)
	}
	if !math.IsNaN(float64(out.MotorTempC)) {
		t.Fatalf("v1 has no motor temp; want NaN, got %v", out.MotorTempC)
	}
	if out.VehicleID != in.VehicleID || out.Seq != in.Seq {
		t.Fatal("identity fields lost in upcast")
	}
}

func TestUnknownVersionRejected(t *testing.T) {
	b, _ := EncodeJSON(TypeTelemetry, 9, sample())
	if _, err := DecodeTelemetryJSON(b); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("got %v", err)
	}
}

func TestValidationRejectsImpossibleValues(t *testing.T) {
	cases := map[string]func(*Telemetry){
		"empty id":    func(x *Telemetry) { x.VehicleID = "" },
		"bad lat":     func(x *Telemetry) { x.Lat = 91 },
		"bad battery": func(x *Telemetry) { x.BatteryPct = 101 },
		"bad speed":   func(x *Telemetry) { x.SpeedKph = -1 },
	}
	for name, mut := range cases {
		x := sample()
		mut(&x)
		b, _ := EncodeJSON(TypeTelemetry, TelemetryVersion, x)
		if _, err := DecodeTelemetryJSON(b); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestGarbageIsCorrupt(t *testing.T) {
	if _, err := DecodeTelemetryJSON([]byte("not json")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v", err)
	}
}

func BenchmarkEncodeJSON(b *testing.B) {
	t := sample()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = EncodeJSON(TypeTelemetry, TelemetryVersion, t)
	}
}

func BenchmarkEncodeBinary(b *testing.B) {
	t := sample()
	buf := make([]byte, 0, 256)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf = t.AppendBinary(buf[:0])
	}
}

func BenchmarkDecodeJSON(b *testing.B) {
	enc, _ := EncodeJSON(TypeTelemetry, TelemetryVersion, sample())
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = DecodeTelemetryJSON(enc)
	}
}

func BenchmarkDecodeBinary(b *testing.B) {
	s := sample()
	enc := s.AppendBinary(nil)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = DecodeTelemetryBinary(enc)
	}
}
