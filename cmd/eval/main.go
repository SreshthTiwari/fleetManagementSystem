// Command eval runs the assistant evaluation suite.
//
//	eval retrieval   retrieval quality of the RAG index (no LLM required)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: eval retrieval [-out file.json]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	out := fs.String("out", "", "write JSON results here")
	_ = fs.Parse(os.Args[2:])
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	switch cmd {
	case "retrieval":
		pg, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 4)
		if err != nil {
			log.Fatal(err)
		}
		defer pg.Close()
		if err := db.Migrate(ctx, pg); err != nil {
			log.Fatal(err)
		}
		res, err := runRetrieval(ctx, pg, "eval/retrieval.json")
		if err != nil {
			log.Fatal(err)
		}
		printRetrieval(res)
		write(*out, res)
	default:
		log.Fatalf("unknown eval %q", cmd)
	}
}

func write(path string, v any) {
	if path == "" {
		return
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		log.Fatal(err)
	}
}
