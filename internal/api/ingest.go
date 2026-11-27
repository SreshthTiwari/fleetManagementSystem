package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
)

// Ingest consumes telemetry, trips and incidents with a private consumer group
// per API process (every instance needs the whole stream) and no committed
// offsets. The group name carries the start time so a restarted API never waits
// for the previous incarnation's member to time out: on restart the view is rebuilt from Redis and then tails the log.
type Ingest struct {
	view     *View
	svc      *Service
	hub      *Hub
	brokers  []string
	group    string
	silence  time.Duration
	lastPoll chan time.Time
}

func NewIngest(svc *Service, brokers []string, instance string, silence time.Duration) *Ingest {
	return &Ingest{view: svc.View, svc: svc, hub: svc.Hub, brokers: brokers,
		group: fmt.Sprintf("api-view-%s-%d", instance, time.Now().UnixMilli()), silence: silence, lastPoll: make(chan time.Time, 1)}
}

func (in *Ingest) Run(ctx context.Context) error {
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(in.brokers...),
		kgo.ConsumerGroup(in.group),
		kgo.ConsumeTopics(events.TopicTelemetry, events.TopicTrips, events.TopicIncidents),
		kgo.DisableAutoCommit(),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()),
		kgo.FetchMaxBytes(16<<20),
	)
	if err != nil {
		return err
	}
	defer cl.Close()

	go in.sweep(ctx)
	go in.broadcastLoop(ctx)

	for ctx.Err() == nil {
		fetches := cl.PollRecords(ctx, 5000)
		if fetches.IsClientClosed() {
			return nil
		}
		fetches.EachRecord(func(r *kgo.Record) {
			switch r.Topic {
			case events.TopicTelemetry:
				t, err := events.DecodeTelemetry(bus.Header(r, "ct"), r.Value)
				if err != nil {
					return // the processor owns DLQ routing; the view just skips
				}
				in.view.Apply(t)
				mIn.Inc()
			case events.TopicTrips:
				env, err := events.DecodeEnvelope(r.Value)
				if err != nil {
					return
				}
				var te events.TripEvent
				if json.Unmarshal(env.Payload, &te) != nil {
					return
				}
				if te.Kind == "dropoff" || te.Kind == "cancelled" {
					in.svc.release(ctx, te.VehicleID, te.TripID)
				}
				b, _ := json.Marshal(wsMsg{T: "trip", D: te})
				in.hub.Broadcast(b)
			case events.TopicIncidents:
				env, err := events.DecodeEnvelope(r.Value)
				if err != nil {
					return
				}
				var inc events.Incident
				if json.Unmarshal(env.Payload, &inc) != nil {
					return
				}
				in.hub.PublishIncident(inc)
				b, _ := json.Marshal(wsMsg{T: "inc", D: inc})
				in.hub.Broadcast(b)
			}
		})
		select {
		case in.lastPoll <- time.Now():
		default:
		}
	}
	return nil
}

// sweep marks silent vehicles offline unless the ingest loop itself stalled.
func (in *Ingest) sweep(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := time.Now()
	stalled := false
	for {
		select {
		case <-ctx.Done():
			return
		case ts := <-in.lastPoll:
			last = ts
		case <-t.C:
			if time.Since(last) > in.silence/2 {
				stalled = true
				continue
			}
			if stalled {
				in.view.Grace()
				stalled = false
				continue
			}
			in.view.MarkSilent(in.silence)
		}
	}
}

// broadcastLoop pushes batched vehicle deltas and periodic summaries to
// WebSocket clients. Deltas are coalesced per vehicle, so the message rate to
// browsers is bounded regardless of the telemetry rate.
func (in *Ingest) broadcastLoop(ctx context.Context) {
	delta := time.NewTicker(500 * time.Millisecond)
	sum := time.NewTicker(2 * time.Second)
	defer delta.Stop()
	defer sum.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-delta.C:
			if in.hub.Count() == 0 {
				in.view.DrainDirty() // keep the dirty set from growing unbounded
				continue
			}
			if d := in.view.DrainDirty(); len(d) > 0 {
				in.hub.Broadcast(encodeVehicles("v", d))
			}
		case <-sum.C:
			mWS.Set(float64(in.hub.Count()))
			if in.hub.Count() == 0 {
				continue
			}
			b, _ := json.Marshal(wsMsg{T: "sum", D: in.view.Summary()})
			in.hub.Broadcast(b)
			if sys, err := in.svc.SystemStats(ctx, true); err == nil {
				b, _ := json.Marshal(wsMsg{T: "sys", D: sys})
				in.hub.Broadcast(b)
			}
		}
	}
}
