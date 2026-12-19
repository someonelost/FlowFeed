// Command replay moves a bounded number of dead tasks back to the task queue.
// Run only after diagnosing/fixing the cause. Effects remain consumer-idempotent.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"strata/internal/messaging"
	"strata/internal/platform"
	store "strata/internal/storage/mysql"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "outbox" {
		check(recoverOutbox(os.Args[2:]))
		return
	}
	n, err := deadLimit(os.Args[1:])
	if err == flag.ErrHelp {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	cfg, err := platform.Load()
	check(err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(n)*5*time.Second+10*time.Second)
	defer cancel()
	replayed, err := messaging.ReplayDead(ctx, cfg.RabbitURL, n)
	fmt.Printf("Replayed %d message(s)\n", replayed)
	check(err)
}

func deadLimit(args []string) (int, error) {
	f := flag.NewFlagSet("replay", flag.ContinueOnError)
	n := f.Int("n", 1, "maximum dead messages to replay (1..100)")
	if err := f.Parse(args); err != nil {
		return 0, err
	}
	if f.NArg() != 0 || *n < 1 || *n > 100 {
		return 0, fmt.Errorf("use replay [-n 1..100] or replay outbox -help")
	}
	return *n, nil
}

func recoverOutbox(args []string) error {
	f := flag.NewFlagSet("replay outbox", flag.ContinueOnError)
	id := f.String("id", "", "exact Outbox event ID")
	target := f.String("target", "", "rabbit or kafka")
	apply := f.Bool("apply", false, "requeue one terminal pending event; defaults to preview")
	recoveryID := f.String("recovery-id", "", "unique operator action ID, required with -apply")
	reason := f.String("reason", "", "why the underlying failure is resolved, required with -apply")
	if err := f.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *id == "" || (*target != "rabbit" && *target != "kafka") || (*apply && (*recoveryID == "" || *reason == "")) {
		return fmt.Errorf("use replay outbox -id EVENT -target rabbit|kafka [-apply -recovery-id ACTION -reason TEXT]")
	}
	cfg, err := platform.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := platform.OpenDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	report, err := store.New(db).RecoverOutbox(ctx, *id, *target, *recoveryID, *reason, *apply)
	if jsonErr := json.NewEncoder(os.Stdout).Encode(report); jsonErr != nil {
		return jsonErr
	}
	return err
}
func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
