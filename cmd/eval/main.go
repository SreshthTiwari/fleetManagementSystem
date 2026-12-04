// Command eval runs the assistant evaluation suite.
//
//	eval retrieval   retrieval quality of the RAG index (no LLM required)
//	eval injection   prompt-injection sanitiser precision/recall (no LLM required)
//	eval validation  tool argument validation accuracy (no LLM required)
//	eval agent       full assistant evaluation against a real model (needs ANTHROPIC_API_KEY)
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
	if cmd == "merge" { // eval merge OUT.json IN1.json IN2.json ...
		if len(os.Args) < 4 {
			log.Fatal("usage: eval merge OUT.json IN.json...")
		}
		runMerge(os.Args[2], os.Args[3:])
		return
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	out := fs.String("out", "", "write JSON results here")
	variants := fs.String("variants", "full,no_rag,closed_book", "agent variants to run")
	runs := fs.Int("runs", 1, "repetitions per scenario and variant")
	scenario := fs.String("scenario", "", "run a single scenario id")
	resume := fs.Bool("resume", false, "keep completed runs already in -out and run only what is missing")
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
	case "injection":
		r, err := runInjection("eval/injection.json")
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("known injections detected: %d/%d\nevasive injections detected: %d/%d\nbenign strings wrongly flagged: %d/%d\n",
			r.MaliciousDetected, r.MaliciousTotal, r.EvasiveDetected, r.EvasiveTotal, r.BenignFlagged, r.BenignTotal)
		for _, m := range r.MissedEvasive {
			fmt.Printf("  evaded: %q\n", m)
		}
		write(*out, r)
	case "validation":
		r := runValidation()
		fmt.Printf("tool argument validation: %d/%d correct\n", r.Correct, r.Cases)
		for _, f := range r.Failures {
			fmt.Println("  FAIL", f)
		}
		write(*out, r)
		if r.Correct != r.Cases {
			os.Exit(1)
		}
	case "agent":
		runAgentEval(ctx, *out, *variants, *runs, *scenario, *resume)
	default:
		log.Fatalf("unknown eval %q", cmd)
	}
}

func ctxBG() context.Context { return context.Background() }

func write(path string, v any) {
	if path == "" {
		return
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		log.Fatal(err)
	}
}

func writeFile(path string, b []byte) error { return os.WriteFile(path, b, 0o644) }
