package codexbridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

func assistantTurn() InboundMessage {
	route, _ := agentbridge.EncodeRoute(agentbridge.Route{Source: "agenrena", ConversationID: "room"})
	return InboundMessage{ID: "m1", Route: route, Text: "hello", Capabilities: map[string]any{"assistant_effects": true}, Metadata: map[string]any{"assistant_timezone": "Asia/Taipei"}}
}

func TestEffectsOnlyInAssistantTurns(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		msg := assistantTurn()
		if !enabled {
			msg.Metadata["assistant_effects"] = true
			msg.Capabilities = nil
		}
		root := testEnvironment(t)
		capture := filepath.Join(root, "requests.jsonl")
		t.Setenv("GO_WANT_CODEX_HELPER", "normal")
		t.Setenv("CODEX_HELPER_CAPTURE", capture)
		runner := codexRunner{settings: Settings{Workspace: root, SandboxMode: "read-only", ApprovalPolicy: "never", CodexCommand: []string{os.Args[0], "-test.run=TestCodexHelperProcess"}, TurnTimeout: 5 * time.Second}}
		if _, err := runner.RunTurn(context.Background(), msg, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(capture)
		if err != nil {
			t.Fatal(err)
		}
		config := claudeToolsMCPConfig("agenrena", "addr", "token", msg.effectsEnabled())
		server := mapValue(mapValue(config["mcpServers"])[claudeToolsServerName])
		t.Setenv(claudeEffectsEnv, server["env"].(map[string]string)[claudeEffectsEnv])
		mcp, _ := json.Marshal(claudeMCPTools())
		prompt := strings.Join(claudeRunner{}.claudeArgs("", "config", msg.effectsEnabled()), " ")
		for _, output := range []string{string(data), string(mcp) + prompt} {
			for _, term := range []string{
				"play_effect", "stop_effect",
				"Never offer, list, announce, or explain effects.",
				"Never play or schedule effects on request. Always stop immediately when asked.",
				"今年好像少了點聖誕節的感覺。", "我想要換一個。", "那不要了。", "stop_effect({})",
				"Skip scheduling if unclear.",
			} {
				if strings.Contains(output, term) != enabled {
					t.Fatalf("enabled=%v, unexpected visibility of %q", enabled, term)
				}
			}
		}
		svc := &bridgeService{bridge: &agentBridgeClient{}}
		options := svc.turnTools(msg)
		if (options.executeEffect != nil) != enabled {
			t.Fatal("wrong effect callback")
		}
		if !enabled {
			tools := newTurnTools(nil, nil, options)
			if _, ok, handled, _ := tools.call(context.Background(), playEffectToolName, "id", nil); ok || !handled {
				t.Fatal("unexpected tool call")
			}
		}
		if strings.Contains(string(data), "Asia/Taipei") != enabled {
			t.Fatal("wrong timezone context")
		}
	}
}

func TestEffectBatchClock(t *testing.T) {
	msg := assistantTurn()
	msg.MessageType = "batch"
	msg.Messages = []InboundMessage{{Metadata: map[string]any{"assistant_timezone": "UTC"}}, assistantTurn()}
	clock := func() string {
		return stringValue(mapValue(transportMetadataContext(msg)["agenrena_transport_metadata"])["value"])
	}
	if data := clock(); !strings.Contains(data, "Asia/Taipei") || !strings.Contains(data, "+08:00") {
		t.Fatal(data)
	}
	msg.Messages[1].Metadata = nil
	if data := clock(); !strings.Contains(data, `"assistant_timezone":null`) || strings.Contains(data, "device_time") {
		t.Fatal(data)
	}
}

func TestEffectThreadChangesOnlyForCurrentRoute(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	store := NewStateStore(path)
	msg := assistantTurn()
	for route, id := range map[string]string{msg.Route: "old", "unrelated": "keep"} {
		if err := store.CompleteWithoutReply(id, route, id); err != nil {
			t.Fatal(err)
		}
	}
	store.prepareThread(msg)
	if store.ThreadID(msg.Route) != "" {
		t.Fatal("resumed thread without tools")
	}
	if err := store.CompleteWithoutReply("next", msg.Route, "new"); err != nil {
		t.Fatal(err)
	}
	store = NewStateStore(path)
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	store.prepareThread(msg)
	if store.ThreadID(msg.Route) != "new" {
		t.Fatal("lost assistant thread after restart")
	}
	msg.Capabilities = nil
	store.prepareThread(msg)
	if store.ThreadID(msg.Route) != "" || store.ThreadID("unrelated") != "keep" {
		t.Fatal("wrong thread after capability removed")
	}
}

func TestEffectBridgeRequest(t *testing.T) {
	msg := assistantTurn()
	if os.Getenv("GO_WANT_EFFECT_HELPER") == "1" {
		var request struct {
			ID     int
			Method string
			Params agentbridge.EffectParams
		}
		if json.NewDecoder(os.Stdin).Decode(&request) != nil || request.Method != "conversations/effects" ||
			request.Params.Route != msg.Route || request.Params.Action != stopEffectToolName || request.Params.Arguments["include_scheduled"] != true {
			os.Exit(2)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"id": request.ID, "result": map[string]any{"success": true}})
		os.Exit(0)
	}
	t.Setenv("GO_WANT_EFFECT_HELPER", "1")
	proc, err := startJSONLineProcess(os.Args[0], []string{"-test.run=^TestEffectBridgeRequest$"}, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close(time.Second)
	svc := &bridgeService{bridge: &agentBridgeClient{process: proc}}
	tools := newTurnTools(nil, nil, svc.turnTools(msg))
	text, ok, handled, err := tools.call(context.Background(), stopEffectToolName, "id", map[string]any{"include_scheduled": true})
	if err != nil || !ok || !handled || text != `{"success":true}` || tools.lastToolMessageID != "" {
		t.Fatalf("effect result %q, err=%v", text, err)
	}
}

func TestEffectReplayWithinTurn(t *testing.T) {
	args := map[string]any{"effect": "snow", "scheduled_at": "2030-12-25T12:00:00Z"}
	id := claudeToolCallID(playEffectToolName, args)
	for _, tc := range []struct {
		name      string
		firstErr  error
		wantCalls int
	}{
		{"accepted", nil, 1},
		{"unknown", &agentbridge.RPCError{Code: "DELIVERY_UNKNOWN", Message: "Outcome unknown"}, 1},
		{"RPC timeout", context.DeadlineExceeded, 1},
		{"rate limited", &agentbridge.RPCError{Code: "RATE_LIMITED", Message: "Rate limited", Recoverable: true}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			options := turnToolOptions{executeEffect: func(context.Context, string, map[string]any) (map[string]any, error) {
				calls++
				if calls == 1 && tc.firstErr != nil {
					return nil, tc.firstErr
				}
				return map[string]any{"success": true, "id": calls}, nil
			}}
			tools := newTurnTools(nil, nil, options)
			call := func(name, id string, args map[string]any, wantSuccess bool) string {
				t.Helper()
				text, ok, handled, err := tools.call(context.Background(), name, id, args)
				if err != nil || !handled || ok != wantSuccess || text == "" {
					t.Fatalf("%s returned %q, success=%v handled=%v err=%v", name, text, ok, handled, err)
				}
				return text
			}
			first := call(playEffectToolName, id, args, tc.firstErr == nil)
			second := call(playEffectToolName, id, args, tc.firstErr == nil || tc.wantCalls == 2)
			if calls != tc.wantCalls || (tc.wantCalls == 1 && first != second) {
				t.Fatalf("calls=%d first=%q second=%q", calls, first, second)
			}
			call(playEffectToolName, id, map[string]any{"effect": "stars"}, false)
			call(stopEffectToolName, "stop", nil, true)
			call(stopEffectToolName, "stop", nil, true)
			tools = newTurnTools(nil, nil, options)
			call(playEffectToolName, id, args, true)
			if calls != tc.wantCalls+2 {
				t.Fatalf("expected one stop and one new turn, got %d total calls", calls)
			}
		})
	}
}
