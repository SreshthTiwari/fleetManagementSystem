// Command migrate applies database migrations and provisions Kafka topics.
package main

import (
	"context"
	"log"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 2)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		log.Fatal(err)
	}
	log.Println("migrations applied")
	brokers := config.List("KAFKA_BROKERS", config.DefaultBrokers)
	for i := 0; ; i++ {
		if err := bus.EnsureTopics(ctx, brokers, bus.DefaultTopics(int32(config.Int("TELEMETRY_PARTITIONS", 12)))); err == nil {
			break
		} else if i > 30 {
			log.Fatalf("topics: %v", err)
		}
		time.Sleep(2 * time.Second)
	}
	log.Println("topics ready")
}
