package fleet

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/anomaly"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
)

func tel(id string, seq uint64) events.Telemetry {
	return events.Telemetry{VehicleID: id, Seq: seq, TS: time.Unix(1700000000+int64(seq)*20, 0).UTC(),
		Lat: 37.75, Lon: -122.45, SpeedKph: 30, BatteryPct: 70, MotorTempC: 50, Status: events.StatusIdle}
}

func TestApplyIsIdempotent(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	for i := 0; i < 3; i++ {
		o := s.Apply(tel("a", 1), 0)
		if i == 0 && o.Duplicate {
			t.Fatal("first apply flagged duplicate")
		}
		if i > 0 && !o.Duplicate {
			t.Fatal("replay not flagged")
		}
	}
	st, _ := s.Get("a")
	if st.LastSeq != 1 || st.Duplicates != 2 {
		t.Fatalf("%+v", st)
	}
}

func TestOutOfOrderIsDroppedAsDuplicate(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	s.Apply(tel("a", 5), 0)
	if !s.Apply(tel("a", 3), 0).Duplicate {
		t.Fatal("stale seq must be dropped")
	}
}

func TestGapsAreCounted(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	s.Apply(tel("a", 1), 0)
	o := s.Apply(tel("a", 5), 0)
	if o.Gap != 3 {
		t.Fatalf("gap=%d", o.Gap)
	}
	if st, _ := s.Get("a"); st.Missed != 3 {
		t.Fatalf("missed=%d", st.Missed)
	}
}

func TestSilentMarksOfflineOnceAndRecovers(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	now := time.Unix(1000, 0)
	s.SetClock(func() time.Time { return now })
	s.Apply(tel("a", 1), 0)
	s.Apply(tel("b", 1), 0)
	now = now.Add(10 * time.Second)
	s.Apply(tel("b", 2), 0)
	silent := s.Silent(5 * time.Second)
	if len(silent) != 1 || silent[0].ID != "a" {
		t.Fatalf("%+v", silent)
	}
	if len(s.Silent(5*time.Second)) != 0 {
		t.Fatal("outage reported twice")
	}
	if o := s.Apply(tel("a", 2), 0); !o.Recovered {
		t.Fatal("recovery not signalled")
	}
}

func TestSuspectPositionDoesNotOverwriteLocation(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	s.Apply(tel("a", 1), 0)
	bad := tel("a", 2)
	bad.Lat = 38.5
	o := s.Apply(bad, 0)
	if !o.Result.SuspectPosition {
		t.Fatal("expected suspect")
	}
	if st, _ := s.Get("a"); st.Lat != 37.75 {
		t.Fatalf("lat overwritten: %v", st.Lat)
	}
}

func TestHydrateDoesNotOverwriteAndDedupes(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	s.Hydrate(State{ID: "a", LastSeq: 10, StatusStr: "idle"}, 2)
	if !s.Apply(tel("a", 9), 2).Duplicate {
		t.Fatal("replay of pre-restart sample must be dropped")
	}
	if s.Apply(tel("a", 11), 2).Duplicate {
		t.Fatal("new sample dropped")
	}
	s.Hydrate(State{ID: "a", LastSeq: 1}, 2)
	if st, _ := s.Get("a"); st.LastSeq != 11 {
		t.Fatal("hydrate overwrote live state")
	}
}

func TestEvictPartitions(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	s.Apply(tel("a", 1), 0)
	s.Apply(tel("b", 1), 1)
	s.Apply(tel("c", 1), 2)
	if n := s.EvictPartitions(map[int32]bool{0: true, 2: true}); n != 2 {
		t.Fatalf("evicted %d", n)
	}
	if s.Len() != 1 || !s.Known("b") {
		t.Fatal("wrong survivors")
	}
}

// Concurrency: many goroutines replaying overlapping sequences must apply each
// sequence number exactly once per vehicle.
func TestConcurrentApplyExactlyOnce(t *testing.T) {
	s := NewStore(anomaly.DefaultConfig())
	const vehicles, seqs, goroutines = 50, 200, 8
	var applied [vehicles]int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for q := uint64(1); q <= seqs; q++ {
				for v := 0; v < vehicles; v++ {
					if !s.Apply(tel(fmt.Sprintf("v%d", v), q), 0).Duplicate {
						mu.Lock()
						applied[v]++
						mu.Unlock()
					}
				}
			}
		}()
	}
	wg.Wait()
	for v, n := range applied {
		if n != seqs {
			t.Fatalf("vehicle %d applied %d times, want %d", v, n, seqs)
		}
	}
}

func BenchmarkApplyParallel(b *testing.B) {
	s := NewStore(anomaly.DefaultConfig())
	var ctr uint64
	var mu sync.Mutex
	b.RunParallel(func(pb *testing.PB) {
		mu.Lock()
		ctr++
		id := fmt.Sprintf("v%d", ctr)
		mu.Unlock()
		seq := uint64(0)
		for pb.Next() {
			seq++
			s.Apply(tel(id, seq), 0)
		}
	})
}
