package codexbridge

import (
	"fmt"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

// bridgeEngine names the agent runtime behind the bridge. Delivery, recovery
// and Agenrena transport are shared; only the runner and these names differ.
type bridgeEngine struct {
	Name       string // CLI command and daemon subcommand
	Display    string // shown to customers in runtime command replies
	AgentType  string // reported to Agenrena
	ClientName string
	EnvPrefix  string // configuration and state directory overrides
	DirName    string // default configuration and state directory name
}

var (
	codexEngine = bridgeEngine{
		Name: "codex", Display: "Codex", AgentType: "codex", ClientName: "agenrena-codex-bridge",
		EnvPrefix: "AGENRENA_CODEX_BRIDGE", DirName: "agenrena-codex-bridge",
	}
	claudeEngine = bridgeEngine{
		Name: "claude", Display: "Claude", AgentType: "claude-code", ClientName: "agenrena-claude-bridge",
		EnvPrefix: "AGENRENA_CLAUDE_BRIDGE", DirName: "agenrena-claude-bridge",
	}
	// Selected once at process start, before any bridge goroutine runs.
	activeEngine = codexEngine
)

// UseClaude selects the Claude Code engine for this process.
func UseClaude() { activeEngine = claudeEngine }

func engineSlashCommands() []agentbridge.SlashCommand {
	return []agentbridge.SlashCommand{
		{Name: "new", Description: fmt.Sprintf("Start a new %s conversation", activeEngine.Display)},
		{Name: "status", Description: fmt.Sprintf("Show the current %s session status", activeEngine.Display)},
	}
}
