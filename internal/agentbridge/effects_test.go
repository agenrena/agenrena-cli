package agentbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestEffectsRequireCurrentAssistantRoute(t *testing.T) {
	route, _ := EncodeRoute(Route{Source: "agenrena", ConversationID: "room"})
	other, _ := EncodeRoute(Route{Source: "agenrena", ConversationID: "other"})
	line, _ := EncodeRoute(Route{Source: "line", ConversationID: "room"})
	calls := 0
	svc := &Service{initialized: true, api: &APIClient{
		BaseURL: "https://api.example/api/agent-api", APIKey: "agr_test",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			var body map[string]any
			if r.Method != "POST" || r.URL.Path != "/api/agent-api/channels/conversations/room/effects/" || r.Header.Get("Authorization") != "Bearer agr_test" || json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Fatalf("unexpected request %v", r)
			}
			switch calls {
			case 1:
				if len(body) != 3 || body["action"] != "play_effect" || body["effect"] != "snow" || body["scheduled_at"] != "2030-12-25T20:00:00+08:00" {
					t.Fatalf("play: %v", body)
				}
				return testJSONResponse(r, 200, map[string]any{"success": true}), nil
			case 2:
				if len(body) != 1 || body["action"] != "stop_effect" {
					t.Fatalf("stop: %v", body)
				}
				return testJSONResponse(r, 503, map[string]any{"error": map[string]any{"code": "UNAVAILABLE"}}), nil
			default:
				t.Fatal("unexpected retry")
			}
			return nil, nil
		})},
	}}
	ctx := context.Background()
	caps := map[string]any{"assistant_effects": true}
	deny := func(p EffectParams) {
		t.Helper()
		before := calls
		if _, err := svc.ExecuteEffect(ctx, p); err == nil || calls != before {
			t.Fatalf("accepted %v", p)
		}
	}
	stop := EffectParams{Route: route, Action: "stop_effect"}
	deny(stop)
	svc.rememberReplyTypes(&IncomingMessage{Route: line, Capabilities: caps})
	deny(EffectParams{Route: line, Action: "stop_effect"})
	svc.rememberReplyTypes(&IncomingMessage{Route: route, Capabilities: caps, DelegationID: "delegated"})
	deny(stop)
	svc.rememberReplyTypes(&IncomingMessage{Route: route, Capabilities: caps})
	deny(EffectParams{Route: other, Action: "stop_effect"})
	deny(EffectParams{Route: route, Action: "stop_effect", Arguments: map[string]any{"action": "play_effect"}})
	deny(EffectParams{Route: route, Action: "play_effect", Arguments: map[string]any{"conversation_id": "other"}})
	play := EffectParams{Route: route, Action: "play_effect", Arguments: map[string]any{"effect": "snow", "scheduled_at": "2030-12-25T20:00:00+08:00"}}
	if result, err := svc.ExecuteEffect(ctx, play); err != nil || result["success"] != true {
		t.Fatalf("result=%v error=%v", result, err)
	}
	if _, err := svc.ExecuteEffect(ctx, stop); err == nil || calls != 2 {
		t.Fatalf("error=%v calls=%d", err, calls)
	}
	svc.rememberReplyTypes(&IncomingMessage{Route: route, Metadata: caps})
	deny(stop)
}

func TestEffectRetryPolicy(t *testing.T) {
	route, _ := EncodeRoute(Route{Source: "agenrena", ConversationID: "room"})
	for _, tc := range []struct {
		name        string
		status      int
		code        string
		recoverable bool
	}{
		{"gateway timeout", 504, "DELIVERY_UNKNOWN", false},
		{"server error", 500, "DELIVERY_UNKNOWN", false},
		{"request timeout", 408, "DELIVERY_UNKNOWN", false},
		{"lost response", 0, "DELIVERY_UNKNOWN", false},
		{"missing confirmation", 200, "DELIVERY_UNKNOWN", false},
		{"rate limited", 429, "RATE_LIMITED", true},
		{"invalid arguments", 400, "API_ERROR", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			svc := &Service{initialized: true, api: &APIClient{
				BaseURL: "https://api.example",
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if tc.status == 0 {
						return nil, context.DeadlineExceeded
					}
					return testJSONResponse(r, tc.status, map[string]any{}), nil
				})},
			}}
			svc.rememberReplyTypes(&IncomingMessage{Route: route, Capabilities: map[string]any{"assistant_effects": true}})
			_, err := svc.ExecuteEffect(context.Background(), EffectParams{
				Route: route, Action: "play_effect", Arguments: map[string]any{"effect": "snow"},
			})
			rpc, ok := err.(*RPCError)
			if !ok || rpc.Code != tc.code || rpc.Recoverable != tc.recoverable || calls != 1 {
				t.Fatalf("error=%#v calls=%d", err, calls)
			}
		})
	}
}
