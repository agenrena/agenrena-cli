package main

import (
	"context"
	"fmt"
	"os"

	"github.com/agenrena/agenrena-cli/internal/codexbridge"
)

const claudeBridgeUsage = "usage: agenrena claude bridge daemon|tools|guidance|setup --workspace <dir>"

func runClaude(ctx context.Context, args []string) error {
	if len(args) < 2 || args[0] != "bridge" {
		return usageError(claudeBridgeUsage)
	}
	codexbridge.UseClaude()
	switch args[1] {
	case "daemon":
		if len(args) != 2 {
			return usageError("usage: agenrena claude bridge daemon")
		}
		if err := codexbridge.RunDaemon(ctx); err != nil {
			return &silentExitError{err: err}
		}
		return nil
	case "tools":
		if len(args) != 2 {
			return usageError("usage: agenrena claude bridge tools")
		}
		if err := codexbridge.RunClaudeToolsMCP(ctx, os.Stdin, os.Stdout); err != nil {
			return &silentExitError{err: err}
		}
		return nil
	case "guidance":
		if len(args) != 2 {
			return usageError("usage: agenrena claude bridge guidance")
		}
		guide, err := codexbridge.Guidance()
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(os.Stdout, guide)
		return err
	case "setup":
		if len(args) != 4 || args[2] != "--workspace" {
			return usageError("usage: agenrena claude bridge setup --workspace <dir>")
		}
		result, err := codexbridge.Configure(args[3])
		if err != nil {
			return err
		}
		result["nextStep"] = "Run `agenrena claude bridge daemon`."
		return writeOK(result)
	default:
		return usageError(fmt.Sprintf("unknown claude bridge command %q", args[1]))
	}
}
