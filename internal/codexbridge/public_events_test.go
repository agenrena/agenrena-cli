package codexbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPublicEventsToolDoesNotSend(t *testing.T) {
	calls := 0
	tools := newTurnTools(nil, nil, turnToolOptions{listPublicEvents: func(_ context.Context, args map[string]any) (map[string]any, error) {
		calls++
		if args["query"] != "tea" {
			t.Fatalf("args=%v", args)
		}
		if calls > 1 {
			return nil, errors.New("permission denied")
		}
		return map[string]any{"events": []any{map[string]any{
			"share_url": "https://example.org/s/e/tea/", "mode": "external",
			"accepts_registration": false, "registration_url": "https://tickets.example.org/tea",
		}}}, nil
	}})
	for _, want := range []bool{true, false} {
		text, ok, handled, err := tools.call(context.Background(), publicEventsToolName, "id", map[string]any{"query": "tea"})
		if !handled || ok != want || err != nil || strings.Contains(text, "https://example.org/s/e/tea/") != want ||
			strings.Contains(text, "https://tickets.example.org/tea") != want || tools.lastToolMessageID != "" || len(tools.sentMessages) != 0 {
			t.Fatalf("result=%q ok=%v handled=%v err=%v", text, ok, handled, err)
		}
	}
	tools.handedOff = true
	if _, ok, _, _ := tools.call(context.Background(), publicEventsToolName, "id", nil); ok || calls != 2 {
		t.Fatal("lookup after handoff")
	}
}

func TestPublicEventsBridgeRequest(t *testing.T) {
	if os.Getenv("GO_WANT_PUBLIC_EVENTS_HELPER") == "1" {
		var request struct {
			ID     int
			Method string
			Params map[string]any
		}
		input := bufio.NewScanner(os.Stdin)
		if !input.Scan() || json.Unmarshal(input.Bytes(), &request) != nil ||
			request.Method != "public-events/list" || request.Params["query"] != "tea" || len(request.Params) != 1 {
			os.Exit(2)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"id": request.ID, "result": map[string]any{"events": []any{}, "next_offset": nil}})
		os.Exit(0)
	}
	t.Setenv("GO_WANT_PUBLIC_EVENTS_HELPER", "1")
	proc, err := startJSONLineProcess(os.Args[0], []string{"-test.run=^TestPublicEventsBridgeRequest$"}, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close(time.Second)
	svc := &bridgeService{bridge: &agentBridgeClient{process: proc}}
	tools := newTurnTools(nil, nil, svc.turnTools(InboundMessage{}))
	text, ok, handled, err := tools.call(context.Background(), publicEventsToolName, "lookup", map[string]any{"query": "tea"})
	if err != nil || !ok || !handled || text != `{"events":[],"next_offset":null}` {
		t.Fatalf("result %s, err=%v", text, err)
	}
}
