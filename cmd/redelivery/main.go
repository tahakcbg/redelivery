package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/tahakcbg/redelivery/internal/cli"
)

func main() {
	os.Exit(run())
}

func run() int {
	// A closed stdout must fail the write, not the process, or cleanup is skipped.
	signal.Ignore(syscall.SIGPIPE)
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(signals, syscall.SIGHUP)
	}
	ctx, drain := context.WithCancel(context.Background())
	defer drain()
	abort := make(chan struct{})
	go func() {
		<-signals
		drain()
		<-signals
		close(abort)
		signal.Stop(signals)
	}()
	return cli.Run(ctx, abort, os.Args[1:], cli.Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr})
}
