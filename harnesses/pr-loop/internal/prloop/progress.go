package prloop

import (
	"fmt"
	"io"
	"time"
)

// Only the terminal gets progress. Finish the last line before writing JSON
// or returning an error, even if the review stopped mid-turn.
type reviewProgress chan string

func (p reviewProgress) show(message string) {
	if p != nil {
		p <- message
	}
}

func startReviewProgress(out io.Writer, interval time.Duration) (reviewProgress, func()) {
	if out == nil {
		return nil, func() {}
	}
	updates := make(reviewProgress)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		start := time.Now()
		var phase string
		for {
			select {
			case next, ok := <-updates:
				if phase != "" {
					fmt.Fprintln(out)
				}
				if !ok {
					return
				}
				phase = next
			case <-tick.C:
				if phase == "" {
					continue
				}
				fmt.Fprint(out, "\r")
			}
			fmt.Fprintf(out, "pr-loop [%ds] %s", int(time.Since(start).Seconds()), phase)
		}
	}()
	return updates, func() { close(updates); <-done }
}
