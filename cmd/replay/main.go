// Command replay moves a bounded number of dead tasks back to the task queue.
// Run only after diagnosing/fixing the cause. Effects remain consumer-idempotent.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"flowfeed/internal/messaging"
	"flowfeed/internal/platform"
)

func main() {
	n := flag.Int("n", 1, "maximum dead messages to replay (1..100)")
	flag.Parse()
	if *n < 1 || *n > 100 {
		fmt.Fprintln(os.Stderr, "n must be 1..100")
		os.Exit(2)
	}
	cfg, err := platform.Load()
	check(err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*n)*5*time.Second+10*time.Second)
	defer cancel()
	replayed, err := messaging.ReplayDead(ctx, cfg.RabbitURL, *n)
	fmt.Printf("Replayed %d message(s)\n", replayed)
	check(err)
}
func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
