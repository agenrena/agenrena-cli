package main

import (
	"context"
	"fmt"
)

func runMemories(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing memories command")
	}
	if args[0] != "page" {
		return usageError(fmt.Sprintf("unknown memories command %q", args[0]))
	}
	return runMemoryPage(ctx, args[1:])
}
