package main

import (
	"fmt"
	"os"

	"peerway/internal/agent"
)

func main() {
	if err := agent.CLI(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "peerway:", err)
		os.Exit(1)
	}
}
