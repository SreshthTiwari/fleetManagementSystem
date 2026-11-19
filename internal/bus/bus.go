// Package bus wraps franz-go with the conventions this platform uses:
// vehicle-ID partition keys, a content-type header, and topic provisioning.
package bus

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
)

// TopicSpec describes a topic to provision.
type TopicSpec struct {
	Name       string
	Partitions int32
}

// DefaultTopics is the platform topic layout.
func DefaultTopics(telemetryPartitions int32) []TopicSpec {
	return []TopicSpec{
		{events.TopicTelemetry, telemetryPartitions},
		{events.TopicTrips, 6},
		{events.TopicIncidents, 6},
		{events.TopicCommands, 6},
		{events.TopicDLQ, 3},
	}
}

// EnsureTopics creates any missing topics (idempotent).
func EnsureTopics(ctx context.Context, brokers []string, specs []TopicSpec) error {
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		return err
	}
	defer cl.Close()
	adm := kadm.NewClient(cl)
	for _, s := range specs {
		res, err := adm.CreateTopics(ctx, s.Partitions, 1, nil, s.Name)
		if err != nil {
			return err
		}
		for _, r := range res {
			if r.Err != nil && !errors.Is(r.Err, kerr.TopicAlreadyExists) {
				return fmt.Errorf("create %s: %w", s.Name, r.Err)
			}
		}
	}
	return nil
}

// Producer is an asynchronous, batching producer. Records are keyed by vehicle
// ID so a vehicle's events always land on one partition, preserving order.
type Producer struct {
	cl     *kgo.Client
	Errors atomic.Uint64
	Sent   atomic.Uint64
}

// NewProducer creates a producer tuned for throughput: lz4 batches, 5ms linger,
// idempotent writes (franz-go default), acks=all.
func NewProducer(brokers []string, opts ...kgo.Opt) (*Producer, error) {
	base := []kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.ProducerBatchCompression(kgo.Lz4Compression()),
		kgo.ProducerLinger(5 * time.Millisecond),
		kgo.ProducerBatchMaxBytes(1 << 20),
		kgo.MaxBufferedRecords(200_000),
		kgo.RecordPartitioner(kgo.UniformBytesPartitioner(64<<10, true, true, nil)),
	}
	cl, err := kgo.NewClient(append(base, opts...)...)
	if err != nil {
		return nil, err
	}
	return &Producer{cl: cl}, nil
}

// Produce enqueues a record without waiting for the broker. When the client's
// buffer is full it blocks, which is the backpressure signal to the caller.
func (p *Producer) Produce(ctx context.Context, topic, key string, value []byte, contentType string) {
	r := &kgo.Record{Topic: topic, Key: []byte(key), Value: value}
	if contentType != "" {
		r.Headers = []kgo.RecordHeader{{Key: "ct", Value: []byte(contentType)}}
	}
	p.cl.Produce(ctx, r, func(_ *kgo.Record, err error) {
		if err != nil {
			p.Errors.Add(1)
			return
		}
		p.Sent.Add(1)
	})
}

// ProduceSync writes one record and waits for the ack.
func (p *Producer) ProduceSync(ctx context.Context, r *kgo.Record) error {
	return p.cl.ProduceSync(ctx, r).FirstErr()
}

// Flush waits for all buffered records.
func (p *Producer) Flush(ctx context.Context) error { return p.cl.Flush(ctx) }

// Client exposes the underlying client for advanced use.
func (p *Producer) Client() *kgo.Client { return p.cl }

func (p *Producer) Close() { p.cl.Close() }

// Header returns a record header value.
func Header(r *kgo.Record, key string) string {
	for _, h := range r.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

// ResetTopics deletes and recreates the given topics. It is used by benchmark
// and e2e scripts to start from an empty log; never call it in production.
func ResetTopics(ctx context.Context, brokers []string, specs []TopicSpec) error {
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		return err
	}
	adm := kadm.NewClient(cl)
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	if _, err := adm.DeleteTopics(ctx, names...); err != nil {
		cl.Close()
		return err
	}
	cl.Close()
	// Deletion is asynchronous on the broker; retry creation until it sticks.
	for i := 0; i < 40; i++ {
		if err := EnsureTopics(ctx, brokers, specs); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return EnsureTopics(ctx, brokers, specs)
}
