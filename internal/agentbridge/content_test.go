package agentbridge

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
)

func TestGetContent(t *testing.T) {
	const link = "https://app.example/s/p/abc/"
	calls := 0
	svc := &Service{initialized: true, api: &APIClient{BaseURL: "https://api.example/api/agent-api", APIKey: "agr_test",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			var body map[string]string
			if r.Method != "POST" || r.URL.String() != "https://api.example/api/agent-api/content/get/" || json.NewDecoder(r.Body).Decode(&body) != nil || body["url"] != link || len(body) != 1 {
				t.Fatalf("unexpected request: %s %s %v", r.Method, r.URL, body)
			}
			switch calls {
			case 1:
				return testJSONResponse(r, 200, map[string]any{"kind": "post", "content": map[string]any{"text": "full"}}), nil
			case 2:
				return testJSONResponse(r, 403, map[string]any{"error": map[string]any{"code": "AGENT_PERMISSION_DENIED"}}), nil
			default:
				return testJSONResponse(r, 404, map[string]any{"error": map[string]any{"code": "CONTENT_NOT_FOUND"}}), nil
			}
		})}}}
	for _, query := range []map[string]any{
		{"type": "communication_profile", "id": "d3ba15da-a202-468c-832f-91757e74212d"},
		{"url": "https://app.example/s/c/abc/"},
		{"url": link, "viewer": "x"}, {"type": "post", "id": 42}, {"url": link + "?id=x"}, {"url": "https://x@y/s/i/id"}, {"url": "https://example.org/s/i/../a"}} {
		if _, err := svc.GetContent(context.Background(), query); err == nil || calls != 0 {
			t.Fatalf("accepted %v", query)
		}
	}
	for _, kind := range ContentKinds() {
		if err := ValidateContentQuery(map[string]any{"type": kind, "id": "d3ba15da-a202-468c-832f-91757e74212d"}); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{"", "AGENT_PERMISSION_DENIED", "CONTENT_NOT_FOUND"} {
		result, err := svc.GetContent(context.Background(), map[string]any{"url": link})
		if want == "" {
			if err != nil || result["kind"] != "post" {
				t.Fatalf("result=%v err=%v", result, err)
			}
		} else if rpc, ok := err.(*RPCError); !ok || rpc.Code != want {
			t.Fatalf("error=%v", err)
		}
		if calls != i+1 {
			t.Fatalf("calls=%d", calls)
		}
	}
}

func TestGetContentRejectsInvalidSuccess(t *testing.T) {
	for _, body := range []string{"", "null", "{", "{}", `{"kind":"post","content":[]}`, `{"kind":"unknown","content":{}}`, `{"kind":"communication_profile","content":{}}`} {
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		svc := &Service{initialized: true, api: &APIClient{BaseURL: "https://api.example", HTTPClient: client}}
		_, err := svc.GetContent(context.Background(), map[string]any{"url": "https://app.example/s/p/abc/"})
		if rpc, ok := err.(*RPCError); !ok || rpc.Code != "API_RESPONSE_INVALID" {
			t.Errorf("response %q: %v", body, err)
		}
	}
}

func TestSharedReferenceRenderedOnce(t *testing.T) {
	const link = "https://example.org/s/c/card/"
	for _, text := range []string{"", "Name\n" + link, link} {
		got := inboundText("share", map[string]any{"text": text, "metadata": map[string]any{"share": map[string]any{"title": "Name", "kind": "communication_profile", "url": link}}}, false)
		if strings.Count(got, link) != 1 || strings.Count(got, "Name") != 1 {
			t.Fatalf("unexpected summary: %q", got)
		}
	}
}

func TestShareSnapshotDisplayFields(t *testing.T) {
	const link = "https://app.example/s/e/demo/"
	event := map[string]string{
		"business_name": "工作室", "starts_at": "2026-12-18T02:00:00+00:00",
		"ends_at": "2026-12-18T03:00:00+00:00", "timezone": "Asia/Taipei", "location_text": "台北",
	}
	for kind, extra := range map[string]map[string]string{
		"post":                  {"description": "摘要"},
		"public_identity":       {"description": "摘要", "identity_type": "business", "handle": "studio"},
		"public_event":          event,
		"communication_profile": {},
	} {
		t.Run(kind, func(t *testing.T) {
			share := map[string]any{
				"kind": kind, "title": "名稱", "url": link, "description": "摘要",
				"business":  map[string]any{"name": "工作室", "id": "private", "photo": "private"},
				"starts_at": event["starts_at"], "ends_at": event["ends_at"],
				"timezone": "Asia/Taipei", "location_text": "台北", "handle": "studio", "identity_type": "business",
				"id": "private", "short_id": "private", "image": map[string]any{"key": "private"},
				"status": "open", "seats_left": 3,
			}
			want := map[string]string{"kind": kind, "title": "名稱", "url": link}
			maps.Copy(want, extra)
			if got := ShareSnapshot(share); !maps.Equal(got, want) {
				t.Fatalf("snapshot = %v, want %v", got, want)
			}
			text := inboundText("share", map[string]any{
				"text": "名稱\n" + link, "metadata": map[string]any{"share": share},
			}, false)
			for _, value := range want {
				if strings.Count(text, value) != 1 {
					t.Errorf("expected %q once in %q", value, text)
				}
			}
			if strings.Contains(text, "private") || share["id"] != "private" {
				t.Fatalf("leaked or mutated snapshot: %s", text)
			}
		})
	}
}

func TestPartialEventSnapshot(t *testing.T) {
	got := ShareSnapshot(map[string]any{
		"kind": "public_event", "title": "活動", "ends_at": nil, "timezone": "  ",
		"location_text": map[string]any{"key": "private"}, "business": map[string]any{"name": []any{"private"}},
	})
	if !maps.Equal(got, map[string]string{"kind": "public_event", "title": "活動"}) {
		t.Fatalf("unexpected snapshot: %v", got)
	}
}
