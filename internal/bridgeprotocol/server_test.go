package bridgeprotocol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

type fakeBackend struct {
	fatal      chan *agentbridge.RPCError
	initialize agentbridge.InitializeParams
	sent       agentbridge.SendParams
	turnUpdate agentbridge.TurnUpdateParams
	handedOff  agentbridge.HandoffParams
	accepted   agentbridge.AcceptCallParams
	left       agentbridge.LeaveCallParams
	closed     bool
	initErr    error
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{fatal: make(chan *agentbridge.RPCError, 1)}
}

func (backend *fakeBackend) Initialize(_ context.Context, params agentbridge.InitializeParams, notify func(agentbridge.Event)) (agentbridge.InitializeResult, error) {
	backend.initialize = params
	notify(agentbridge.Event{Method: "bridge/status", Params: agentbridge.Status{State: "connected"}})
	if backend.initErr != nil {
		return agentbridge.InitializeResult{}, backend.initErr
	}
	return agentbridge.InitializeResult{
		ProtocolVersion: 1, ServerInfo: agentbridge.ServerInfo{Name: "test", Version: "1"}, State: "connected",
	}, nil
}

func (backend *fakeBackend) Send(_ context.Context, params agentbridge.SendParams) (agentbridge.SendResult, error) {
	backend.sent = params
	return agentbridge.SendResult{MessageID: "out", ClientMessageID: params.ClientMessageID}, nil
}

func (backend *fakeBackend) UpdateTurn(_ context.Context, params agentbridge.TurnUpdateParams) (agentbridge.TurnUpdateResult, error) {
	backend.turnUpdate = params
	return agentbridge.TurnUpdateResult{Accepted: true}, nil
}

func (backend *fakeBackend) Handoff(_ context.Context, params agentbridge.HandoffParams) (agentbridge.HandoffResult, error) {
	backend.handedOff = params
	return agentbridge.HandoffResult{Responder: "human", SwitchedAt: "2026-08-04T00:00:00Z"}, nil
}

func (backend *fakeBackend) AcceptCall(_ context.Context, params agentbridge.AcceptCallParams) (agentbridge.AcceptCallResult, error) {
	backend.accepted = params
	return agentbridge.AcceptCallResult{CallID: params.CallID, Media: agentbridge.CallMedia{
		Transport: "unix-socket", SocketPath: "/tmp/media.sock", ProtocolVersion: 1,
		Format: "pcm_s16le", SampleRateHz: 24000, Channels: 1, FrameDurationMS: 20,
	}}, nil
}

func (backend *fakeBackend) LeaveCall(_ context.Context, params agentbridge.LeaveCallParams) (agentbridge.LeaveCallResult, error) {
	backend.left = params
	return agentbridge.LeaveCallResult{CallID: params.CallID, State: "ended"}, nil
}

func (backend *fakeBackend) Fatal() <-chan *agentbridge.RPCError { return backend.fatal }
func (backend *fakeBackend) Close() error {
	backend.closed = true
	return nil
}

func TestServerRunsInitializeSendAndShutdown(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"hermes","version":"1"},"agent":{"type":"hermes"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"messages/send","params":{"route":"v1.route","text":"reply","clientMessageId":"client-1"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"shutdown","params":{}}`,
	}, "\n") + "\n"
	backend := newFakeBackend()
	var output bytes.Buffer
	server := NewServer(strings.NewReader(input), &output, backend)
	if err := server.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if backend.initialize.Agent.Type != "hermes" || backend.sent.Text != "reply" || !backend.closed {
		t.Fatalf("backend init=%+v sent=%+v closed=%v", backend.initialize, backend.sent, backend.closed)
	}
	lines := decodeOutputLines(t, output.String())
	if len(lines) != 4 {
		t.Fatalf("lines=%d output=%s", len(lines), output.String())
	}
	if lines[0]["method"] != "bridge/status" {
		t.Fatalf("first output=%v", lines[0])
	}
	if numericID(lines[1]["id"]) != 1 || numericID(lines[2]["id"]) != 2 || numericID(lines[3]["id"]) != 3 {
		t.Fatalf("unexpected response ids: %v", lines)
	}
}

func TestServerDispatchesHandoffAfterInitialize(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"hermes","version":"1"},"agent":{"type":"hermes"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"conversations/handoff","params":{"route":"v1.route","reason":"Needs a refund decision."}}`,
		`{"jsonrpc":"2.0","id":3,"method":"shutdown","params":{}}`,
	}, "\n") + "\n"
	backend := newFakeBackend()
	var output bytes.Buffer
	if err := NewServer(strings.NewReader(input), &output, backend).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if backend.handedOff.Route != "v1.route" || backend.handedOff.Reason != "Needs a refund decision." {
		t.Fatalf("handoff params=%+v", backend.handedOff)
	}
	lines := decodeOutputLines(t, output.String())
	result, ok := lines[2]["result"].(map[string]any)
	if !ok || result["responder"] != "human" {
		t.Fatalf("handoff response=%v", lines[2])
	}
}

func TestServerDispatchesTurnUpdateAfterInitialize(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"codex","version":"1"},"agent":{"type":"codex"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"turns/update","params":{"route":"v1.route","replyTo":"message-1","turnId":"turn-1","sequence":2,"status":"thinking","stage":"reasoning"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"shutdown","params":{}}`,
	}, "\n") + "\n"
	backend := newFakeBackend()
	var output bytes.Buffer
	if err := NewServer(strings.NewReader(input), &output, backend).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if backend.turnUpdate.TurnID != "turn-1" || backend.turnUpdate.Status != "thinking" {
		t.Fatalf("turn update=%+v", backend.turnUpdate)
	}
	lines := decodeOutputLines(t, output.String())
	result, ok := lines[2]["result"].(map[string]any)
	if !ok || result["accepted"] != true {
		t.Fatalf("turn update response=%v", lines[2])
	}
}

func TestServerDispatchesCallAcceptAndLeaveAfterInitialize(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"openclaw","version":"1"},"agent":{"type":"openclaw"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"calls/accept","params":{"callId":"call-1","audio":{"sampleRateHz":16000},"realtime":{"transport":"webrtc"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"calls/leave","params":{"callId":"call-1"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"shutdown","params":{}}`,
	}, "\n") + "\n"
	backend := newFakeBackend()
	var output bytes.Buffer
	if err := NewServer(strings.NewReader(input), &output, backend).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if backend.accepted.CallID != "call-1" || backend.accepted.Audio == nil ||
		backend.accepted.Audio.SampleRateHz != 16000 || backend.accepted.Realtime == nil ||
		backend.accepted.Realtime.Transport != "webrtc" || backend.left.CallID != "call-1" {
		t.Fatalf("accepted=%+v left=%+v", backend.accepted, backend.left)
	}
	lines := decodeOutputLines(t, output.String())
	acceptResult, ok := lines[2]["result"].(map[string]any)
	if !ok || acceptResult["callId"] != "call-1" {
		t.Fatalf("accept response=%v", lines[2])
	}
	leaveResult, ok := lines[3]["result"].(map[string]any)
	if !ok || leaveResult["state"] != "ended" {
		t.Fatalf("leave response=%v", lines[3])
	}
}

func TestServerRejectsSendBeforeInitializeAndUnknownMethod(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":"a","method":"messages/send","params":{"text":"x"}}`,
		`{"jsonrpc":"2.0","id":"b","method":"unknown","params":{}}`,
		`{"jsonrpc":"2.0","id":"d","method":"conversations/handoff","params":{"route":"v1.route"}}`,
		`{"jsonrpc":"2.0","id":"c","method":"shutdown","params":{}}`,
	}, "\n") + "\n"
	backend := newFakeBackend()
	var output bytes.Buffer
	if err := NewServer(strings.NewReader(input), &output, backend).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decodeOutputLines(t, output.String())
	if nestedCode(lines[0]) != "NOT_INITIALIZED" || nestedCode(lines[1]) != "METHOD_NOT_FOUND" ||
		nestedCode(lines[2]) != "NOT_INITIALIZED" {
		t.Fatalf("output=%s", output.String())
	}
}

func TestServerReturnsInitializationErrorAndTerminalExit(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"hermes","version":"1"},"agent":{"type":"hermes"}}}` + "\n"
	backend := newFakeBackend()
	backend.initErr = &agentbridge.RPCError{Code: "AUTH_REQUIRED", Message: "login required"}
	var output bytes.Buffer
	err := NewServer(strings.NewReader(input), &output, backend).Run(context.Background())
	var terminal *TerminalError
	if !errors.As(err, &terminal) {
		t.Fatalf("err=%v", err)
	}
	lines := decodeOutputLines(t, output.String())
	if len(lines) != 2 || nestedCode(lines[1]) != "AUTH_REQUIRED" {
		t.Fatalf("output=%s", output.String())
	}
}

func TestServerRejectsNonIntegerRequestID(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1.5,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":{},"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"shutdown","params":{}}`,
	}, "\n") + "\n"
	var output bytes.Buffer
	if err := NewServer(strings.NewReader(input), &output, newFakeBackend()).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decodeOutputLines(t, output.String())
	if len(lines) != 3 || nestedCode(lines[0]) != "PROTOCOL_INVALID" || nestedCode(lines[1]) != "PROTOCOL_INVALID" {
		t.Fatalf("output=%s", output.String())
	}
}

func decodeOutputLines(t *testing.T, output string) []map[string]any {
	t.Helper()
	result := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		var value map[string]any
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		result = append(result, value)
	}
	return result
}

func nestedCode(value map[string]any) string {
	errorValue, _ := value["error"].(map[string]any)
	data, _ := errorValue["data"].(map[string]any)
	code, _ := data["code"].(string)
	return code
}

func numericID(value any) int {
	if number, ok := value.(float64); ok {
		return int(number)
	}
	return 0
}

func (backend *fakeBackend) ListPublicEvents(_ context.Context, args map[string]any) (map[string]any, error) {
	return map[string]any{"events": []any{args["query"]}, "next_offset": nil}, nil
}

func TestPublicEventsRPC(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"public-events/list"}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"test","version":"1"},"agent":{"type":"test"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"public-events/list","params":{"query":"coffee"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"public-events/list","params":[1]}`,
		`{"jsonrpc":"2.0","id":4,"method":"public-events/list","params":null}`,
		`{"jsonrpc":"2.0","id":5,"method":"public-events/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"shutdown"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := NewServer(strings.NewReader(input), &out, newFakeBackend()).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decodeOutputLines(t, out.String())
	if len(lines) != 8 || lines[0]["error"] == nil || lines[4]["error"] == nil || lines[5]["error"] == nil || lines[6]["result"] == nil {
		t.Fatalf("expected initialization and params errors: %v", lines)
	}
	page, ok := lines[3]["result"].(map[string]any)
	if !ok || page["events"].([]any)[0] != "coffee" {
		t.Fatalf("page = %v", lines[3])
	}
}

func (backend *fakeBackend) GetContent(_ context.Context, args map[string]any) (map[string]any, error) {
	return map[string]any{"kind": args["type"], "results": []any{map[string]any{"content": map[string]any{"id": args["ids"].([]any)[0]}}}}, nil
}

func TestContentRPC(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"content/get"}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"test","version":"1"},"agent":{"type":"test"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"content/get","params":{"type":"post","ids":["123"]}}`,
		`{"jsonrpc":"2.0","id":3,"method":"content/get","params":[]}`,
		`{"jsonrpc":"2.0","id":4,"method":"shutdown"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := NewServer(strings.NewReader(input), &out, newFakeBackend()).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decodeOutputLines(t, out.String())
	if len(lines) != 6 || lines[0]["error"] == nil || lines[4]["error"] == nil || lines[3]["result"].(map[string]any)["kind"] != "post" {
		t.Fatalf("unexpected content RPC responses: %v", lines)
	}
}

func (backend *fakeBackend) ExecuteEffect(_ context.Context, p agentbridge.EffectParams) (map[string]any, error) {
	return map[string]any{"success": p.Route == "route" && p.Action == "play_effect" && p.Arguments["effect"] == "snow"}, nil
}

func TestEffectsRPC(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"conversations/effects"}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"test","version":"1"},"agent":{"type":"test"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"conversations/effects","params":{"route":"route","action":"play_effect","arguments":{"effect":"snow"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"conversations/effects","params":[]}`,
		`{"jsonrpc":"2.0","id":4,"method":"shutdown"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := NewServer(strings.NewReader(input), &out, newFakeBackend()).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decodeOutputLines(t, out.String())
	if len(lines) != 6 || lines[0]["error"] == nil || lines[4]["error"] == nil || lines[3]["result"].(map[string]any)["success"] != true {
		t.Fatalf("unexpected effect RPC responses: %v", lines)
	}
}
