package geo

import (
	"math"
	"testing"
)

func TestHaversineKnownDistance(t *testing.T) {
	// SF City Hall -> Oakland City Hall is ~13.4 km.
	d := HaversineM(37.7793, -122.4193, 37.8044, -122.2712)
	if d < 13000 || d > 13800 {
		t.Fatalf("got %.0f m", d)
	}
	if HaversineM(1, 2, 1, 2) != 0 {
		t.Fatal("zero distance expected")
	}
}

func TestMoveTowardConverges(t *testing.T) {
	lat, lon := 37.70, -122.50
	tl, tn := 37.78, -122.40
	total := HaversineM(lat, lon, tl, tn)
	steps := 0
	for {
		var arrived bool
		lat, lon, arrived = MoveToward(lat, lon, tl, tn, 500)
		steps++
		if arrived {
			break
		}
		if steps > 1000 {
			t.Fatal("did not converge")
		}
	}
	if math.Abs(float64(steps)-math.Ceil(total/500)) > 1 {
		t.Fatalf("steps=%d total=%.0f", steps, total)
	}
}

func TestOffsetRoundTrip(t *testing.T) {
	lat, lon := Offset(37.75, -122.45, 1000, 0)
	if d := HaversineM(37.75, -122.45, lat, lon); math.Abs(d-1000) > 1 {
		t.Fatalf("got %v", d)
	}
}

func TestBearing(t *testing.T) {
	if b := BearingDeg(0, 0, 1, 0); math.Abs(b) > 0.01 {
		t.Fatalf("north bearing %v", b)
	}
	if b := BearingDeg(0, 0, 0, 1); math.Abs(b-90) > 0.01 {
		t.Fatalf("east bearing %v", b)
	}
}
