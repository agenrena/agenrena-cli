package agentbridge

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestPublicEventsReadOnly(t *testing.T) {
	calls := 0
	svc := &Service{initialized: true, api: &APIClient{
		BaseURL: "https://api.example/api/agent-api", APIKey: "agr_test",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer agr_test" || r.URL.Path != "/api/agent-api/public-events/" || r.Body != nil {
				t.Fatalf("request %v", r)
			}
			if calls == 1 {
				if r.URL.Query().Get("offset") != "5" || r.URL.Query().Get("query") != "A&B" {
					t.Fatalf("query %v", r.URL)
				}
				return testJSONResponse(r, 200, map[string]any{"events": []any{"event"}, "next_offset": 10}), nil
			}
			return testJSONResponse(r, 403, map[string]any{"error": map[string]any{"code": "AGENT_PERMISSION_DENIED"}}), nil
		})},
	}}
	ctx := context.Background()
	for _, args := range []map[string]any{{"host_id": "other"}, {"query": strings.Repeat("字", 101)}, {"offset": 1.5}, {"offset": "5"}, {"query": nil}, {"start": "2026-12-12T00:00:00Z", "end": "2027-04-12T00:00:00Z"}} {
		if _, err := svc.ListPublicEvents(ctx, args); err == nil || calls != 0 {
			t.Fatalf("accepted args %v", args)
		}
	}
	page, err := svc.ListPublicEvents(ctx, map[string]any{"query": "A&B", "offset": float64(5)})
	if err != nil || page["next_offset"] != float64(10) || calls != 1 {
		t.Fatalf("page=%v err=%v", page, err)
	}
	_, err = svc.ListPublicEvents(ctx, nil)
	if rpc, ok := err.(*RPCError); !ok || rpc.Code != "AGENT_PERMISSION_DENIED" || calls != 2 {
		t.Fatalf("denied err=%v calls=%d", err, calls)
	}
}
