// Command topics provisions the Kafka topics used by the platform.
package main

import (
	"context"
	"flag"
	"log"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
)

func main() {
	parts := flag.Int("telemetry-partitions", config.Int("TELEMETRY_PARTITIONS", 12), "partitions for the telemetry topic")
	reset := flag.Bool("reset", false, "delete and recreate topics (benchmarks/tests only)")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	brokers := config.List("KAFKA_BROKERS", config.DefaultBrokers)
	if *reset {
		if err := bus.ResetTopics(ctx, brokers, bus.DefaultTopics(int32(*parts))); err != nil {
			log.Fatalf("reset: %v", err)
		}
	}
	for i := 0; ; i++ {
		err := bus.EnsureTopics(ctx, brokers, bus.DefaultTopics(int32(*parts)))
		if err == nil {
			break
		}
		if i > 20 {
			log.Fatalf("ensure topics: %v", err)
		}
		log.Printf("waiting for kafka: %v", err)
		time.Sleep(2 * time.Second)
	}
	log.Printf("topics ready (telemetry partitions=%d)", *parts)
}
