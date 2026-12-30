package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

var errStopped = errors.New("stopped by a signal")

type inFlightKey struct{}

// StopOnSignal returns a context that the first SIGINT or SIGTERM ends: no new call is begun. Calls in flight finish,
// because they are paid for; the second signal ends them too, and a third one the program.
func StopOnSignal() (ctx context.Context, end func()) {
	calls, kill := context.WithCancel(context.Background())
	ctx, stop := context.WithCancelCause(context.WithValue(calls, inFlightKey{}, calls))
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		fmt.Fprintln(os.Stderr, "\nStopping: no new call is made, those in flight finish. Once more ends them too.")
		stop(errStopped)
		<-signals
		signal.Stop(signals)
		kill()
	}()
	return ctx, func() {
		signal.Stop(signals)
		kill()
	}
}

// inFlight returns the context of a call that has begun.
func inFlight(ctx context.Context) context.Context {
	if calls, ok := ctx.Value(inFlightKey{}).(context.Context); ok {
		return calls
	}
	return ctx
}
