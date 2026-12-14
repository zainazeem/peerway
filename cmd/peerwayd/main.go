package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"peerway/internal/agent"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := agent.Daemon(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "peerwayd:", err)
		os.Exit(1)
	}
}
