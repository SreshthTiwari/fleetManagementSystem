// Command replay re-drives recorded events.
//
//	replay dlq    [-reason-contains S] [-limit N] [-dry-run]
//	    Re-publishes dead-lettered records to the topic they came from, keeping
//	    key and codec header. Use after the cause of the failure (an unknown
//	    schema version, a bug) has been fixed; records that still fail return
//	    to the DLQ with a fresh reason.
//
//	replay rewind -group G -to 2026-12-03T10:00:00Z [-clear-state]
//	    Moves a stopped consumer group's committed offsets back to a point in
//	    time. The processor skips (vehicle, seq) pairs it has already applied,
//	    so rewinding alone re-processes nothing for vehicles whose state is
//	    still in Redis; -clear-state wipes the Redis read model so the replay
//	    rebuilds it, and Postgres sinks are idempotent so re-delivery is safe.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: replay dlq|rewind [flags]")
	}
	switch os.Args[1] {
	case "dlq":
		replayDLQ(os.Args[2:])
	case "rewind":
		rewind(os.Args[2:])
	default:
		log.Fatalf("unknown subcommand %q", os.Args[1])
	}
}

func hdr(r *kgo.Record, k string) string {
	for _, h := range r.Headers {
		if h.Key == k {
			return string(h.Value)
		}
	}
	return ""
}

func replayDLQ(args []string) {
	fs := flag.NewFlagSet("dlq", flag.ExitOnError)
	contains := fs.String("reason-contains", "", "only replay records whose dlq-reason contains this text")
	limit := fs.Int("limit", 0, "stop after this many replayed records (0 = all)")
	dry := fs.Bool("dry-run", false, "count by reason, publish nothing")
	_ = fs.Parse(args)

	ctx := context.Background()
	brokers := config.List("KAFKA_BROKERS", config.DefaultBrokers)
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(events.TopicDLQ),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		log.Fatal(err)
	}
	defer cl.Close()
	adm := kadm.NewClient(cl)
	ends, err := adm.ListEndOffsets(ctx, events.TopicDLQ)
	if err != nil {
		log.Fatal(err)
	}
	want := map[int32]int64{} // partition -> end offset
	ends.Each(func(o kadm.ListedOffset) {
		if o.Offset > 0 {
			want[o.Partition] = o.Offset
		}
	})

	byReason := map[string]int{}
	var replayed, skipped int
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for len(want) > 0 && pctx.Err() == nil {
		fetches := cl.PollFetches(pctx)
		fetches.EachRecord(func(r *kgo.Record) {
			end, ok := want[r.Partition]
			if !ok {
				return
			}
			if r.Offset+1 >= end {
				delete(want, r.Partition)
			}
			reason := hdr(r, "dlq-reason")
			byReason[trunc(reason, 70)]++
			if (*contains != "" && !strings.Contains(reason, *contains)) || (*limit > 0 && replayed >= *limit) {
				skipped++
				return
			}
			if *dry {
				replayed++
				return
			}
			var keep []kgo.RecordHeader
			for _, h := range r.Headers {
				if !strings.HasPrefix(h.Key, "dlq-") {
					keep = append(keep, h)
				}
			}
			src := hdr(r, "dlq-src-topic")
			if src == "" {
				src = events.TopicTelemetry
			}
			if err := cl.ProduceSync(ctx, &kgo.Record{Topic: src, Key: r.Key, Value: r.Value, Headers: keep}).FirstErr(); err != nil {
				log.Fatalf("republish: %v", err)
			}
			replayed++
		})
	}
	keys := make([]string, 0, len(byReason))
	for k := range byReason {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Printf("dlq records by reason:\n")
	for _, k := range keys {
		fmt.Printf("  %6d  %s\n", byReason[k], k)
	}
	verb := "replayed"
	if *dry {
		verb = "would replay"
	}
	fmt.Printf("%s %d, skipped %d\n", verb, replayed, skipped)
}

func rewind(args []string) {
	fs := flag.NewFlagSet("rewind", flag.ExitOnError)
	group := fs.String("group", "fleet-processor", "consumer group (must have no active members)")
	to := fs.String("to", "", "RFC3339 timestamp to rewind to")
	topics := fs.String("topics", events.TopicTelemetry+","+events.TopicTrips, "comma-separated topics")
	clear := fs.Bool("clear-state", false, "delete the Redis read model so the replay rebuilds it")
	_ = fs.Parse(args)
	ts, err := time.Parse(time.RFC3339, *to)
	if err != nil {
		log.Fatalf("-to: %v", err)
	}
	ctx := context.Background()
	cl, err := kgo.NewClient(kgo.SeedBrokers(config.List("KAFKA_BROKERS", config.DefaultBrokers)...))
	if err != nil {
		log.Fatal(err)
	}
	defer cl.Close()
	adm := kadm.NewClient(cl)
	listed, err := adm.ListOffsetsAfterMilli(ctx, ts.UnixMilli(), strings.Split(*topics, ",")...)
	if err != nil {
		log.Fatal(err)
	}
	resp, err := adm.CommitOffsets(ctx, *group, listed.Offsets())
	if err != nil {
		log.Fatalf("commit offsets (is the group still running?): %v", err)
	}
	if err := resp.Error(); err != nil {
		log.Fatalf("commit offsets (is the group still running?): %v", err)
	}
	fmt.Printf("group %s rewound to %s on %s\n", *group, ts.Format(time.RFC3339), *topics)
	if *clear {
		rc := redis.NewClient(&redis.Options{Addr: config.Str("REDIS_ADDR", config.DefaultRedis)})
		defer rc.Close()
		var n int
		it := rc.Scan(ctx, 0, "veh:*", 1000).Iterator()
		for it.Next(ctx) {
			rc.Del(ctx, it.Val())
			n++
		}
		rc.Del(ctx, "fleet:geo")
		fmt.Printf("cleared %d read-model keys\n", n)
	}
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
