package codexbridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/agenrena/agenrena-cli/internal/buildinfo"
)

// Claude Code has no per-thread dynamic tools, so the bridge tools reach it as
// an MCP server. Claude Code starts `agenrena claude bridge tools`, which
// forwards each call to the daemon over a loopback socket bound to one turn.
const (
	claudeToolsServerName = "agenrena"
	claudeToolsAddrEnv    = "AGENRENA_CLAUDE_TOOLS_ADDR"
	claudeEffectsEnv      = "AGENRENA_CLAUDE_ASSISTANT_EFFECTS"
	claudeToolsTokenEnv   = "AGENRENA_CLAUDE_TOOLS_TOKEN"
	claudeToolCallTimeout = 2 * time.Minute
	maxClaudeToolLine     = 8 * 1024 * 1024
)

type claudeToolRequest struct {
	Token     string         `json:"token"`
	Tool      string         `json:"tool"`
	CallID    string         `json:"callId"`
	Arguments map[string]any `json:"arguments"`
}

type claudeToolResponse struct {
	Text    string `json:"text"`
	Success bool   `json:"success"`
}

type claudeToolHandler func(ctx context.Context, tool, callID string, args map[string]any) (text string, success bool, err error)

// claudeToolServer serves tool calls for one turn. Calls are serialized because
// the tool contract keeps per-turn state such as the handoff and image limits.
type claudeToolServer struct {
	listener net.Listener
	token    string
	ctx      context.Context
	handle   claudeToolHandler

	mu    sync.Mutex
	fatal error
	wait  sync.WaitGroup
}

func startClaudeToolServer(ctx context.Context, handle claudeToolHandler) (*claudeToolServer, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &claudeToolServer{listener: listener, token: hex.EncodeToString(secret), ctx: ctx, handle: handle}
	server.wait.Add(1)
	go server.serve()
	return server, nil
}

func (server *claudeToolServer) Addr() string { return server.listener.Addr().String() }

// Fatal returns the error that must end the turn, if a tool reported one.
func (server *claudeToolServer) Fatal() error {
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.fatal
}

func (server *claudeToolServer) Close() {
	_ = server.listener.Close()
	server.wait.Wait()
}

func (server *claudeToolServer) serve() {
	defer server.wait.Done()
	for {
		conn, err := server.listener.Accept()
		if err != nil {
			return
		}
		server.wait.Add(1)
		go func() {
			defer server.wait.Done()
			server.serveConn(conn)
		}()
	}
}

func (server *claudeToolServer) serveConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(claudeToolCallTimeout))
	line, err := readLimitedLine(bufio.NewReader(conn), maxClaudeToolLine)
	if err != nil {
		return
	}
	var request claudeToolRequest
	if json.Unmarshal(line, &request) != nil || subtle.ConstantTimeCompare([]byte(request.Token), []byte(server.token)) != 1 {
		return
	}
	server.mu.Lock()
	var response claudeToolResponse
	if server.fatal != nil {
		response.Text = "This turn has ended; no further tool calls are accepted."
	} else {
		text, success, handleErr := server.handle(server.ctx, request.Tool, request.CallID, request.Arguments)
		response = claudeToolResponse{Text: text, Success: success}
		if handleErr != nil {
			server.fatal = handleErr
		}
	}
	server.mu.Unlock()
	_ = json.NewEncoder(conn).Encode(response)
}

func readLimitedLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > limit {
			return nil, errors.New("line exceeds size limit")
		}
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) && len(line) > 0 {
				return line, nil
			}
			return nil, err
		}
	}
}

// claudeToolsMCPConfig is the --mcp-config document that starts the tools server.
func claudeToolsMCPConfig(agenrenaBin, addr, token string, effects bool) map[string]any {
	return map[string]any{"mcpServers": map[string]any{
		claudeToolsServerName: map[string]any{
			"type": "stdio", "command": agenrenaBin, "args": []string{"claude", "bridge", "tools"},
			"env": map[string]string{claudeToolsAddrEnv: addr, claudeToolsTokenEnv: token, claudeEffectsEnv: strconv.FormatBool(effects)},
		},
	}}
}

func claudeMCPTools() []mcpTool {
	tools := []mcpTool{}
	for _, definition := range chatToolDefinitions(os.Getenv(claudeEffectsEnv) == "true") {
		tools = append(tools, mcpTool{
			Name: stringValue(definition["name"]), Description: stringValue(definition["description"]),
			InputSchema: mapValue(definition["inputSchema"]),
		})
	}
	return tools
}

// RunClaudeToolsMCP is the stdio MCP server Claude Code starts for one turn.
func RunClaudeToolsMCP(ctx context.Context, input io.Reader, output io.Writer) error {
	addr, token := os.Getenv(claudeToolsAddrEnv), os.Getenv(claudeToolsTokenEnv)
	if addr == "" || token == "" {
		return errors.New("the Agenrena tools server must be started by the Claude bridge")
	}
	return serveMCP(ctx, input, output, func(ctx context.Context, request rpcMessage) (any, error) {
		switch request.Method {
		case "initialize":
			protocolVersion := stringValue(decodeMap(request.Params)["protocolVersion"])
			if protocolVersion == "" {
				protocolVersion = "2025-06-18"
			}
			return map[string]any{
				"protocolVersion": protocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
				"serverInfo":      map[string]any{"name": "agenrena-claude-tools", "title": "Agenrena", "version": buildinfo.Version},
			}, nil
		case "ping":
			return map[string]any{}, nil
		case "tools/list":
			return map[string]any{"tools": claudeMCPTools()}, nil
		case "tools/call":
			params := decodeMap(request.Params)
			name := stringValue(params["name"])
			arguments, err := toolArguments(params)
			if err != nil {
				return textResult(err.Error(), true), nil
			}
			response, err := forwardClaudeTool(ctx, addr, token, name, arguments)
			if err != nil {
				return textResult("The Agenrena bridge did not answer this tool call: "+err.Error(), true), nil
			}
			return textResult(response.Text, !response.Success), nil
		default:
			return nil, fmt.Errorf("unsupported MCP method: %s", request.Method)
		}
	})
}

// claudeToolCallID is stable for identical calls, so a retried call settles the
// earlier delivery instead of publishing a second message.
func claudeToolCallID(name string, arguments map[string]any) string {
	encoded, _ := json.Marshal(arguments)
	sum := sha256.Sum256(append([]byte(name+"\x00"), encoded...))
	return "claude-" + hex.EncodeToString(sum[:12])
}

func forwardClaudeTool(ctx context.Context, addr, token, name string, arguments map[string]any) (claudeToolResponse, error) {
	if arguments == nil {
		arguments = map[string]any{}
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return claudeToolResponse{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(claudeToolCallTimeout))
	request := claudeToolRequest{Token: token, Tool: name, CallID: claudeToolCallID(name, arguments), Arguments: arguments}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return claudeToolResponse{}, err
	}
	line, err := readLimitedLine(bufio.NewReader(conn), maxClaudeToolLine)
	if err != nil {
		return claudeToolResponse{}, err
	}
	var response claudeToolResponse
	if err := json.Unmarshal(line, &response); err != nil {
		return claudeToolResponse{}, err
	}
	if strings.TrimSpace(response.Text) == "" && !response.Success {
		return claudeToolResponse{}, errors.New("empty tool response")
	}
	return response, nil
}
