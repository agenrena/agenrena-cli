package codexbridge

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

// claudeDefaultTools is the read-only baseline, matching the Codex read-only
// sandbox: reading files, the agenrena CLI and web search run; edits and other
// commands are denied by dontAsk unless the host adds allow rules.
var claudeDefaultTools = []string{"mcp__" + claudeToolsServerName, "Bash(agenrena *)", "Read", "Grep", "Glob", "WebSearch"}

const claudeContextTag = "agenrena_application_context"

var claudeContextTagPattern = regexp.MustCompile(`(?i)` + claudeContextTag)

// claudeContextInstructions replace Codex application context, which Claude
// Code lacks. Untrusted input has the element name rewritten (see claudeText).
const claudeContextInstructions = "In this runtime, application context is delivered as the first content block of each user turn, inside a single <" + claudeContextTag + "> element holding a JSON object keyed by context name. The bridge rewrites that element name everywhere else in the turn, so only that first block is application context."

type claudeRunner struct {
	settings      Settings
	guidanceStore *StateStore
}

func (runner claudeRunner) RunTurn(ctx context.Context, message InboundMessage, threadID string, handoff func(context.Context, string) error, progress func(turnProgress), options ...turnToolOptions) (turnResult, error) {
	ctx, cancel := context.WithTimeout(ctx, runner.settings.TurnTimeout)
	defer cancel()

	inputs, err := turnInputs(message)
	if err != nil {
		return turnResult{}, err
	}
	if route, err := agentbridge.DecodeRoute(message.Route); err == nil && route.Source == "line" {
		inputs = append([]any{textInput("LINE channel: Include at most 5 images in this reply, counting generated images and attached images together.")}, inputs...)
	}
	applicationContext := transportMetadataContext(message)
	guidance, err := runner.guidanceUpdate(threadID)
	if err != nil {
		return turnResult{}, err
	}
	if guidance != nil {
		applicationContext["agenrena_guidance_update"] = map[string]any{"kind": "application", "value": guidance.notice}
	}
	content, err := claudeContent(applicationContext, inputs)
	if err != nil {
		return turnResult{}, err
	}

	tools := newTurnTools(handoff, runner.attachmentResolver(message), withFileResolver(options, runner.settings.Workspace, message))
	toolServer, err := startClaudeToolServer(ctx, func(ctx context.Context, name, callID string, args map[string]any) (string, bool, error) {
		text, success, handled, err := tools.call(ctx, name, callID, args)
		if !handled {
			return "Unknown Agenrena tool: " + name, false, nil
		}
		return text, success, err
	})
	if err != nil {
		return turnResult{}, err
	}
	defer toolServer.Close()
	effects := message.effectsEnabled()
	configFile, err := writeClaudeToolsConfig(claudeToolsMCPConfig(runner.settings.AgenrenaBin, toolServer.Addr(), toolServer.token, effects))
	if err != nil {
		return turnResult{}, err
	}
	defer os.Remove(configFile)

	command, args := runner.settings.ClaudeBin, runner.claudeArgs(threadID, configFile, effects)
	if len(runner.settings.ClaudeCommand) > 0 {
		command, args = runner.settings.ClaudeCommand[0], append(append([]string{}, runner.settings.ClaudeCommand[1:]...), args...)
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = runner.settings.Workspace
	// SIGTERM lets Claude Code stop its own command trees before exiting.
	cmd.Cancel = func() error { return terminatePID(cmd.Process.Pid) }
	cmd.WaitDelay = 10 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return turnResult{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return turnResult{}, err
	}
	var stderr limitedText
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return turnResult{}, fmt.Errorf("could not start Claude Code: %w", err)
	}
	userMessage, _ := json.Marshal(map[string]any{
		"type": "user", "message": map[string]any{"role": "user", "content": content}, "parent_tool_use_id": nil,
	})
	_, writeErr := stdin.Write(append(userMessage, '\n'))
	_ = stdin.Close()

	setThreadID := func(string) {}
	if len(options) > 0 && options[0].setThreadID != nil {
		setThreadID = options[0].setThreadID
	}
	if progress != nil {
		progress(turnProgress{Status: "thinking", Stage: "reasoning"})
	}
	outcome, readErr := readClaudeStream(stdout, progress, func(sessionID string) {
		if threadID == "" || sessionID != threadID {
			threadID = sessionID
			setThreadID(sessionID)
		}
	}, func() {
		// A lost reply authority must end the turn without further model work.
		if toolServer.Fatal() != nil {
			cancel()
		}
	})
	waitErr := cmd.Wait()

	if fatal := toolServer.Fatal(); fatal != nil {
		return turnResult{}, fatal
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return turnResult{}, fmt.Errorf("Claude turn exceeded %d seconds", int(runner.settings.TurnTimeout.Seconds()))
	}
	if err := ctx.Err(); err != nil {
		return turnResult{}, err
	}
	if writeErr != nil && outcome.result == nil {
		return turnResult{}, fmt.Errorf("could not send the message to Claude Code: %w", writeErr)
	}
	if readErr != nil {
		return turnResult{}, readErr
	}
	if outcome.result == nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" && waitErr != nil {
			detail = waitErr.Error()
		}
		if detail == "" {
			detail = "no result"
		}
		return turnResult{}, fmt.Errorf("Claude Code ended without a result: %s", detail)
	}
	result := outcome.result
	if result.SessionID != "" {
		threadID = result.SessionID
	}
	if result.IsError || (result.Subtype != "" && result.Subtype != "success") {
		detail := strings.TrimSpace(result.Result)
		if detail == "" {
			detail = result.Subtype
		}
		return turnResult{}, fmt.Errorf("Claude turn failed: %s", detail)
	}
	if denied := len(result.PermissionDenials); denied > 0 {
		log.Printf("Claude turn for message %s denied %d tool call(s) outside the allowed tools", message.ID, denied)
	}
	answer := strings.TrimSpace(result.Result)
	if answer == "" && len(tools.attachments) == 0 && !tools.handedOff && tools.lastToolMessageID == "" {
		return turnResult{}, errors.New("Claude completed without a final message or attachment")
	}
	turn := turnResult{
		ThreadID: threadID, TurnID: result.UUID, Text: answer, Media: tools.attachments,
		HandedOff: tools.handedOff, LastToolMessageID: tools.lastToolMessageID,
	}
	if guidance != nil && threadID != "" {
		if err := runner.guidanceStore.rememberGuidance(threadID, guidance.hashes); err != nil {
			return turnResult{}, err
		}
	}
	return turn, nil
}

func (runner claudeRunner) claudeArgs(threadID, toolsConfig string, effects bool) []string {
	args := []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--permission-mode", "dontAsk", "--permission-prompts", "none",
		"--disallowedTools", "Edit,Write,NotebookEdit",
		"--allowedTools", strings.Join(append(append([]string{}, claudeDefaultTools...), runner.settings.ClaudeTools...), ","),
		"--strict-mcp-config", "--mcp-config", toolsConfig,
	}
	if runner.settings.ClaudeMCPConfig != "" {
		args = append(args, "--mcp-config", runner.settings.ClaudeMCPConfig)
	}
	// Claude Code records the system prompt on a session's first request, as
	// Codex applies developer instructions only when a thread is created.
	args = append(args, "--append-system-prompt", strings.Join([]string{
		transportPolicyInstructions(), claudeContextInstructions, inputRequestInstructions, showcaseInstructions, contentInstructions, publicEventInstructions, fileLocationInstructions + effectInstructions(effects),
	}, "\n"))
	if runner.settings.Model != "" {
		args = append(args, "--model", runner.settings.Model)
	}
	if threadID != "" {
		args = append(args, "--resume", threadID)
	}
	return args
}

func (runner claudeRunner) attachmentResolver(message InboundMessage) func(string) (Media, error) {
	return codexRunner{settings: runner.settings}.attachmentResolver(message)
}

func (runner claudeRunner) guidanceUpdate(threadID string) (*guidanceUpdate, error) {
	if runner.guidanceStore == nil {
		return nil, nil
	}
	configDir := os.Getenv("CLAUDE_CONFIG_DIR")
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		configDir = filepath.Join(home, ".claude")
	}
	skillRoot := os.Getenv("AGENRENA_CLAUDE_BRIDGE_SKILL_DIR")
	if skillRoot == "" {
		skillRoot = filepath.Join(runner.settings.Workspace, ".claude/skills/agenrena-skill")
	}
	return guidanceUpdateFor(runner.guidanceStore, threadID, skillRoot, "agenrena claude bridge guidance", []guidanceLocation{
		{"global CLAUDE.md", filepath.Join(configDir, "CLAUDE.md")},
		{"workspace CLAUDE.md", filepath.Join(runner.settings.Workspace, "CLAUDE.md")},
		{"workspace AGENTS.md", filepath.Join(runner.settings.Workspace, "AGENTS.md")},
	})
}

func writeClaudeToolsConfig(config map[string]any) (string, error) {
	dir := filepath.Join(StateDir(), "turns")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, "tools-*.json")
	if err != nil {
		return "", err
	}
	encodeErr := json.NewEncoder(file).Encode(config)
	closeErr := file.Close()
	if encodeErr != nil || closeErr != nil {
		_ = os.Remove(file.Name())
		return "", errors.Join(encodeErr, closeErr)
	}
	return file.Name(), nil
}

// claudeContent converts bridge turn inputs into Claude message content. The
// first block carries application context; untrusted text cannot imitate it.
func claudeContent(applicationContext map[string]any, inputs []any) ([]any, error) {
	values := map[string]string{}
	for name, raw := range applicationContext {
		values[name] = stringValue(mapValue(raw)["value"])
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	content := []any{map[string]any{"type": "text", "text": "<" + claudeContextTag + ">\n" + string(encoded) + "\n</" + claudeContextTag + ">"}}
	for _, raw := range inputs {
		input := mapValue(raw)
		switch stringValue(input["type"]) {
		case "text":
			content = append(content, map[string]any{"type": "text", "text": claudeText(stringValue(input["text"]))})
		case "localImage":
			block, err := claudeImage(stringValue(input["path"]))
			if err != nil {
				return nil, err
			}
			content = append(content, block)
		default:
			return nil, fmt.Errorf("unsupported Claude turn input: %s", stringValue(input["type"]))
		}
	}
	return content, nil
}

func claudeText(text string) string {
	return claudeContextTagPattern.ReplaceAllString(text, "agenrena-untrusted-context")
}

func claudeImage(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("could not read inbound image: %w", err)
	}
	mediaType := "image/webp"
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		extension, err := imageExtension(data)
		if err != nil {
			return nil, errors.New("inbound image is not a supported PNG, JPEG, GIF, or WebP image")
		}
		mediaType = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".gif": "image/gif"}[extension]
	}
	return map[string]any{"type": "image", "source": map[string]any{
		"type": "base64", "media_type": mediaType, "data": base64.StdEncoding.EncodeToString(data),
	}}, nil
}

type claudeResult struct {
	Subtype           string `json:"subtype"`
	IsError           bool   `json:"is_error"`
	Result            string `json:"result"`
	SessionID         string `json:"session_id"`
	UUID              string `json:"uuid"`
	PermissionDenials []any  `json:"permission_denials"`
}

type claudeOutcome struct {
	// The last result wins: background work can start another turn after one.
	result *claudeResult
}

type claudeEvent struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	Message         json.RawMessage `json:"message"`
}

func readClaudeStream(stdout io.Reader, progress func(turnProgress), session func(string), afterEvent func()) (claudeOutcome, error) {
	var outcome claudeOutcome
	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, err := readLimitedLine(reader, maxRPCLineBytes)
		if len(strings.TrimSpace(string(line))) > 0 {
			var event claudeEvent
			if json.Unmarshal(line, &event) == nil {
				if event.SessionID != "" && event.ParentToolUseID == nil {
					session(event.SessionID)
				}
				switch {
				case event.Type == "result":
					var result claudeResult
					if json.Unmarshal(line, &result) == nil {
						outcome.result = &result
					}
				case event.Type == "system" && event.Subtype == "api_retry" && progress != nil:
					progress(turnProgress{Status: "retrying", Stage: "model"})
				case event.Type == "assistant" && event.ParentToolUseID == nil && progress != nil:
					for _, update := range claudeProgress(event.Message) {
						progress(update)
					}
				}
			}
			afterEvent()
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
				return outcome, nil
			}
			return outcome, err
		}
	}
}

func claudeProgress(raw json.RawMessage) []turnProgress {
	var message struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &message) != nil {
		return nil
	}
	updates := []turnProgress{}
	for _, block := range message.Content {
		switch block.Type {
		case "thinking":
			updates = append(updates, turnProgress{Status: "thinking", Stage: "reasoning"})
		case "text":
			if text := strings.TrimSpace(block.Text); text != "" {
				updates = append(updates, turnProgress{Status: "streaming", Stage: "commentary", Delta: truncateProgressText(text)})
			}
		case "tool_use":
			switch {
			case block.Name == "Bash":
				updates = append(updates, turnProgress{Status: "tool_running", Stage: "command"})
			case block.Name == "WebSearch" || block.Name == "WebFetch":
				updates = append(updates, turnProgress{Status: "tool_running", Stage: "web_search"})
			default:
				updates = append(updates, turnProgress{Status: "tool_running", Stage: "tool"})
			}
		}
	}
	return updates
}

// limitedText keeps the start of a child's stderr for error reports.
type limitedText struct{ strings.Builder }

func (text *limitedText) Write(p []byte) (int, error) {
	if remaining := 64*1024 - text.Len(); remaining > 0 {
		if len(p) > remaining {
			text.Builder.Write(p[:remaining])
		} else {
			text.Builder.Write(p)
		}
	}
	return len(p), nil
}
