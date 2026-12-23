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
		{"content"}, {"content", "list"}, {"content", "get"}, {"get_content", "--url", share, "--id", testEventID},
		{"get_content", "--id", testEventID}, {"get_content", "--type", "post", "--id", "bcr_customer"},
		{"get_content", "--type", "user", "--id", testEventID}, {"get_content", "--viewer", "other"},
		{"get_content", "--url", share, "--url", share}, {"get_content", "--url", "file:///s/p/x"},
		{"get_content", "--url", "https://app.example/s/plan/abc/"},
		{"get_content", "--url", "https://app.example/s/c/abc/"},
		{"content", "get", "--type", "communication_profile", "--id", testEventID},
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
		args []string
		want map[string]string
		kind string
	}{
		{[]string{"content", "get", "--url", share}, map[string]string{"url": share}, "public_identity"},
		{[]string{"get_content", "--type", "public_identity", "--id", testEventID}, map[string]string{"type": "public_identity", "id": testEventID}, "public_identity"},
	} {
		calls := 0
		http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			var body map[string]string
			if r.Method != "POST" || r.URL.String() != "https://api.example/api/agent-api/content/get/" || r.Header.Get("Authorization") != "Bearer agr_test" || json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body, tc.want) {
				t.Fatalf("unexpected request: %s %s %v", r.Method, r.URL, body)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"kind":"` + tc.kind + `","content":{"display_name":"小林"}}`))}, nil
		})
		if err := run(context.Background(), tc.args); err != nil || calls != 1 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
	for _, body := range []string{"", "null", "{", "{}", `{"kind":"post","content":[]}`, `{"kind":"unknown","content":{}}`} {
		http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		err := run(context.Background(), []string{"content", "get", "--url", share})
		if err == nil || buildErrorEnvelope(err).Error.Code != "API_RESPONSE_INVALID" {
			t.Errorf("response %q: %v", body, err)
		}
	}
}
