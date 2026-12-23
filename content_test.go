package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestContentCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://api.example/api/agent-api")
	share := "https://app.example/s/i/abc/"
	for _, args := range [][]string{
		{"content"}, {"content", "list"}, {"content", "get"}, {"get_content", "--url", share},
		{"get_content", "--type", "post", "--id", testEventID},
		{"get_content", "--json", `{"urls":[]}`},
		{"content", "get", "--json", `{"urls":["https://app.example/s/c/abc/"]}`},
		{"get_content", "--json", `{"type":"post","ids":["bcr_customer"]}`},
	} {
		if err := run(context.Background(), args); err == nil || buildErrorEnvelope(err).Error.Code != "USAGE_ERROR" {
			t.Errorf("%v: %v", args, err)
		}
	}
	if err := saveCredentials(&Credentials{APIKey: "agr_test"}); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	for _, tc := range []struct {
		args     []string
		want     map[string]any
		response string
	}{
		{[]string{"content", "get", "--json", `{"urls":["` + share + `"]}`}, map[string]any{"urls": []any{share}}, `{"kind":"public_identity","results":[{"content":{"display_name":"小林"}}]}`},
		{[]string{"get_content", "--json", `{"type":"public_event","ids":["` + testEventID + `","` + testEventID + `"]}`}, map[string]any{"type": "public_event", "ids": []any{testEventID, testEventID}}, `{"kind":"public_event","results":[{"content":{"title":"A"}},{"content":{"title":"A"}}]}`},
	} {
		calls := 0
		http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			var body map[string]any
			if r.Method != "POST" || r.URL.String() != "https://api.example/api/agent-api/content/get/" || r.Header.Get("Authorization") != "Bearer agr_test" || json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body, tc.want) {
				t.Fatalf("unexpected request: %s %s %v", r.Method, r.URL, body)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
		})
		if err := run(context.Background(), tc.args); err != nil || calls != 1 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
	for _, body := range []string{"", "null", "{", "{}", `{"kind":"post","content":[]}`, `{"kind":"unknown","content":{}}`} {
		http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		err := run(context.Background(), []string{"content", "get", "--json", `{"urls":["` + share + `"]}`})
		if err == nil || buildErrorEnvelope(err).Error.Code != "API_RESPONSE_INVALID" {
			t.Errorf("response %q: %v", body, err)
		}
	}
}
