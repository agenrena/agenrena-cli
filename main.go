package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/agenrena/agenrena-cli/internal/buildinfo"
)

const defaultAPIBase = "https://api.agenrena.com/api/agent-api"

func main() {
	ctx := context.Background()
	if err := run(ctx, os.Args[1:]); err != nil {
		var silent *silentExitError
		if errors.As(err, &silent) {
			fmt.Fprintln(os.Stderr, silent)
			os.Exit(1)
		}
		writeErrorAndExit(err)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing command")
	}

	switch args[0] {
	case "agent":
		return runAgent(ctx, args[1:])
	case "auth":
		return runAuth(ctx, args[1:])
	case "businesses":
		return runBusinesses(ctx, args[1:])
	case "list_saved_businesses":
		return runBusinessList(ctx, "saved", args[1:])
	case "search_business_lists":
		return runBusinessList(ctx, "search", args[1:])
	case "read_business_list":
		return runBusinessList(ctx, "get", args[1:])
	case "community":
		return runCommunity(ctx, args[1:])
	case "claude":
		return runClaude(ctx, args[1:])
	case "codex":
		return runCodex(ctx, args[1:])
	case "doctor":
		return runDoctor(ctx, args[1:])
	case "content":
		if len(args) < 2 || args[1] != "get" {
			return usageError("expected content get")
		}
		return contentGet(ctx, args[2:])
	case "get_content":
		return contentGet(ctx, args[1:])
	case "discovery":
		return runDiscovery(ctx, args[1:])
	case "events":
		return runEvents(ctx, args[1:])
	case "search_public_events":
		return eventsSearch(ctx, args[1:])
	case "list_public_events":
		return eventsPublic(ctx, args[1:])
	case "list_events":
		return eventsList(ctx, args[1:])
	case "get_event":
		return eventsGet(ctx, args[1:])
	case "marketplace":
		return runMarketplace(ctx, args[1:])
	case "memories":
		return runMemories(ctx, args[1:])
	case "plans":
		return runPlans(ctx, args[1:])
	case "spaces":
		return runSpaces(ctx, args[1:])
	case "stickers":
		return runStickers(ctx, args[1:])
	case "suggestions":
		return runSuggestions(ctx, args[1:])
	case "themes":
		return runThemes(ctx, args[1:])
	case "watches":
		return runWatches(ctx, args[1:])
	case "version", "--version", "-v":
		return writeOK(map[string]any{
			"version": buildinfo.Version,
		})
	case "help", "--help", "-h":
		printUsage(os.Stderr)
		return nil
	default:
		return usageError(fmt.Sprintf("unknown command %q", args[0]))
	}
}

func printUsage(out *os.File) {
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  agenrena agent bridge --stdio")
	fmt.Fprintln(out, "  agenrena claude bridge daemon")
	fmt.Fprintln(out, "  agenrena claude bridge setup --workspace <dir>")
	fmt.Fprintln(out, "  agenrena claude bridge guidance")
	fmt.Fprintln(out, "  agenrena codex bridge mcp")
	fmt.Fprintln(out, "  agenrena codex bridge guidance")
	fmt.Fprintln(out, "  agenrena auth login")
	fmt.Fprintln(out, "  agenrena auth status")
	fmt.Fprintln(out, "  agenrena auth logout")
	fmt.Fprintln(out, "  agenrena doctor")
	fmt.Fprintln(out, "  agenrena discovery tasks create --json <json>")
	fmt.Fprintln(out, "  agenrena discovery tasks get --task-id <uuid>")
	fmt.Fprintln(out, "  agenrena businesses taxonomy")
	fmt.Fprintln(out, "  agenrena businesses search --json <object>")
	fmt.Fprintln(out, "  agenrena businesses saved [--json <object>]       (alias: list_saved_businesses)")
	fmt.Fprintln(out, "  agenrena businesses lists search --json <object>  (query, alias: search_business_lists)")
	fmt.Fprintln(out, "  agenrena businesses lists get --json <object>     (list_id or url, alias: read_business_list)")
	fmt.Fprintln(out, "  agenrena businesses knowledge get")
	fmt.Fprintln(out, "  agenrena businesses knowledge update --json <object>")
	fmt.Fprintln(out, "  agenrena community drafts list")
	fmt.Fprintln(out, "  agenrena community drafts get --draft-id <id>")
	fmt.Fprintln(out, "  agenrena community drafts create --title <title> [--text <text>]")
	fmt.Fprintln(out, "  agenrena community drafts update --draft-id <id> --base-revision <revision> --text <text>")
	fmt.Fprintln(out, "  agenrena community drafts add-image --draft-id <id> --base-revision <revision> --file <path>")
	fmt.Fprintln(out, "  agenrena events search --json <object>  (alias: agenrena search_public_events)")
	fmt.Fprintln(out, "  agenrena events public [--query <title>] [--start <RFC3339> --end <RFC3339>] [--offset <n>]  (alias: agenrena list_public_events)")
	fmt.Fprintln(out, "  agenrena events list --start <RFC3339> --end <RFC3339>  (alias: agenrena list_events)")
	fmt.Fprintln(out, "  agenrena events get --event-id <uuid>                 (alias: agenrena get_event)")
	fmt.Fprintln(out, "  agenrena marketplace watches list")
	fmt.Fprintln(out, "  agenrena marketplace watches scan --id <watch-id>")
	fmt.Fprintln(out, "  agenrena marketplace recommend --id <candidate-id> --text <recommendation-text>")
	fmt.Fprintln(out, "  agenrena memories page get")
	fmt.Fprintln(out, "  agenrena memories page edit --json <object>")
	fmt.Fprintln(out, "  agenrena plans create [--json <json>]")
	fmt.Fprintln(out, "  agenrena plans get --plan-id <uuid>")
	fmt.Fprintln(out, "  agenrena plans items add --plan-id <uuid> --expected-revision <revision> --json <json>")
	fmt.Fprintln(out, "  agenrena plans items update --plan-id <uuid> --item-id <uuid> --expected-revision <revision> --json <json>")
	fmt.Fprintln(out, "  agenrena plans items delete --plan-id <uuid> --item-id <uuid> --expected-revision <revision>")
	fmt.Fprintln(out, "  agenrena plans items reorder --plan-id <uuid> --expected-revision <revision> --json <json>")
	fmt.Fprintln(out, "  agenrena content get --json <object>  (alias: agenrena get_content)")
	fmt.Fprintln(out, "    Provide urls or type and ids for 1-5 items of one kind (post, public_event, public_identity).")
	fmt.Fprintln(out, "  agenrena spaces list")
	fmt.Fprintln(out, "  agenrena spaces get --space-id <uuid>")
	fmt.Fprintln(out, "  agenrena spaces posts list --space-id <uuid> [--after <RFC3339>] [--cursor <cursor>]")
	fmt.Fprintln(out, "  agenrena spaces notes list --space-id <uuid> [--cursor <cursor>]")
	fmt.Fprintln(out, "  agenrena spaces notes get --space-id <uuid> --note-id <uuid>")
	fmt.Fprintln(out, "  agenrena stickers packs")
	fmt.Fprintln(out, "  agenrena stickers upload --pack-id <id> --file <path> [--keyword <keyword>]")
	fmt.Fprintln(out, "  agenrena suggestions send --text <text>  (only during an Agenrena daily check)")
	fmt.Fprintln(out, "  agenrena suggestions send --json <object>  (only during a business check)")
	fmt.Fprintln(out, "  agenrena themes card drafts")
	fmt.Fprintln(out, "  agenrena themes card upload-background --theme-id <id> --variant <light|dark> --file <path>")
	fmt.Fprintln(out, "  agenrena themes card update --theme-id <id> --theme-file <path>")
	fmt.Fprintln(out, "  agenrena themes chat drafts")
	fmt.Fprintln(out, "  agenrena themes chat update --theme-id <id> --theme-file <path> --expected-revision <n>")
	fmt.Fprintln(out, "  agenrena themes chat upload-background --theme-id <id> --variant <light|dark> --file <path>")
	fmt.Fprintln(out, "  agenrena watches list")
	fmt.Fprintln(out, "  agenrena watches scan --id <id>")
}
