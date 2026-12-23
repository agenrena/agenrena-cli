package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

const (
	testEventID = "14aa741a-8fcb-4b1d-a759-1234567890ab"
	eventStart  = "2026-12-14T00:00:00+08:00"
	eventEnd    = "2026-12-15T00:00:00+08:00"
)

func TestEventUsage(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	for _, args := range [][]string{
		{"events", "search", "--json", "{}"}, {"search_public_events"},
		{"events", "public", "--host", "other"}, {"list_public_events", "--offset", "-1"},
		{"list_public_events", "--offset", "1.2"}, {"events", "public", "--query", " "},
		{"events", "public", "--query", "abc", "--query", "def"}, {"list_public_events", "--end", eventEnd},
		{"events"}, {"events", "create"}, {"events", "list"}, {"get_event"},
		{"list_events", "--start", eventStart},
		{"events", "list", "--end", eventEnd, "--start"},
		{"events", "list", "--start", "2026-12-14T00:00:00", "--end", eventEnd},
		{"events", "list", "--start", eventStart, "--end", "2026-12-13T16:00:00Z"},
		{"events", "list", "--start", eventEnd, "--end", eventStart},
		{"events", "list", "--start", eventStart, "--end", "2027-03-16T00:00:01+08:00"},
		{"events", "list", "--start", eventStart, "--end", eventEnd, "--start", eventStart},
		{"events", "list", "--start", eventStart, "--end", eventEnd, "--extra", "1"},
		{"events", "get", "--event-id", "../agents/me"},
		{"events", "get", "--event-id", testEventID, "--event-id", testEventID},
		{"get_event", "--unknown", testEventID},
	} {
		err := run(context.Background(), args)
		if err == nil || buildErrorEnvelope(err).Error.Code != "USAGE_ERROR" {
			t.Errorf("run(%v) = %v, want USAGE_ERROR before authentication", args, err)
		}
	}
	if _, err := eventListQuery([]string{"--start", eventStart, "--end", "2027-03-16T00:00:00+08:00"}); err != nil {
		t.Errorf("exactly 92 days: %v", err)
	}
}

func TestEventCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test"}); err != nil {
		t.Fatal(err)
	}
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	list := []string{"events", "list", "--end", eventEnd, "--start", eventStart}
	get := []string{"events", "get", "--event-id", strings.ToUpper(testEventID)}
	detail := "/events/" + testEventID + "/"
	row := `{"id":"` + testEventID + `","cancelled_at":"2026-12-13T12:00:00Z"}`
	large := "[" + strings.Repeat(`{"description":"`+strings.Repeat("課", 2000)+`"},`, 499) + row + "]"
	for _, tc := range []struct {
		name            string
		args            []string
		path            string
		status          int
		body, key, code string
	}{
		{"public", []string{"events", "public"}, "/public-events/", 200, `{"events":[],"next_offset":null}`, "", ""},
		{"public alias", []string{"list_public_events", "--query", " 茶 & 咖啡 ", "--start", eventStart, "--end", eventEnd, "--offset", "5"}, "/public-events/", 200, `{"events":[{"share_url":"https://example.org/s/e/coffee/","seats_left":2}],"next_offset":10}`, "", ""},
		{"public denied", []string{"list_public_events"}, "/public-events/", 403, `{"error":{"code":"AGENT_PERMISSION_DENIED"}}`, "", "AGENT_PERMISSION_DENIED"},
		{"list", list, "/events/", 200, "[" + row + "]", "events", ""},
		{"empty", append([]string{"list_events"}, list[2:]...), "/events/", 200, "[]", "events", ""},
		{"full calendar", list, "/events/", 200, large, "events", ""},
		{"get", get, detail, 200, `{"id":"` + testEventID + `","responses":[{"response":"going"}]}`, "event", ""},
		{"get alias", []string{"get_event", "--event-id", testEventID}, detail, 200, row, "event", ""},
		{"permission", list, "/events/", 403, `{"error":{"code":"AGENT_PERMISSION_DENIED","params":{"required_permission":"events.read"}}}`, "", "AGENT_PERMISSION_DENIED"},
		{"unavailable", get, detail, 404, `{"error":{"code":"CHAT_EVENT_NOT_FOUND"}}`, "", "CHAT_EVENT_NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodGet || r.URL.Path != "/api/agent-api"+tc.path || r.Body != nil || r.Header.Get("Authorization") != "Bearer agr_test" {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				}
				if tc.path == "/events/" {
					q := r.URL.Query()
					if len(q) != 2 || q.Get("start") != eventStart || q.Get("end") != eventEnd {
						t.Errorf("unexpected range %q", r.URL.RawQuery)
					}
				} else if tc.name == "public alias" {
					q := r.URL.Query()
					if len(q) != 4 || q.Get("query") != "茶 & 咖啡" || q.Get("offset") != "5" || q.Get("start") != eventStart || q.Get("end") != eventEnd {
						t.Errorf("bad public query %v", q)
					}
				} else if r.URL.RawQuery != "" {
					t.Errorf("unexpected query %q", r.URL.RawQuery)
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			output, err := os.CreateTemp(t.TempDir(), "stdout")
			if err != nil {
				t.Fatal(err)
			}
			defer output.Close()
			original := os.Stdout
			defer func() { os.Stdout = original }()
			os.Stdout = output
			err = run(context.Background(), tc.args)
			if calls != 1 {
				t.Fatalf("got %d requests, want 1", calls)
			}
			if tc.code != "" {
				if err == nil || buildErrorEnvelope(err).Error.Code != tc.code {
					t.Fatalf("got %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := output.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			var result struct {
				OK   bool
				Data json.RawMessage
			}
			if err := json.NewDecoder(output).Decode(&result); err != nil {
				t.Fatal(err)
			}
			var want, got any
			if err := json.Unmarshal([]byte(tc.body), &want); err != nil {
				t.Fatal(err)
			}
			if tc.key != "" {
				var data map[string]json.RawMessage
				if err := json.Unmarshal(result.Data, &data); err != nil {
					t.Fatal(err)
				}
				result.Data = data[tc.key]
			}
			if err := json.Unmarshal(result.Data, &got); err != nil {
				t.Fatal(err)
			}
			if !result.OK || !reflect.DeepEqual(got, want) {
				t.Errorf("unexpected data.%s", tc.key)
			}
		})
	}
}

func TestPersonalEventSearch(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test"}); err != nil {
		t.Fatal(err)
	}
	const response = `{"results":[{"id":"event-id","host_identity_id":"host-id","can_inquire":true,"summary":"親子體驗"}]}`
	const filters = `{"city_id":9007199254740993,"query":"親子"}`
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	calls := 0
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.RequestURI() != "/api/agent-api/public-events/search/" || r.Header.Get("Authorization") != "Bearer agr_test" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil || string(body["city_id"]) != "9007199254740993" || string(body["query"]) != `"親子"` {
			t.Fatalf("bad event search body: %v", body)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	for _, args := range [][]string{{"events", "search", "--json", filters}, {"search_public_events", "--json", filters}} {
		checkBusinessCommand(t, args, 200, response)
	}
	if calls != 2 {
		t.Fatalf("got %d requests, want 2", calls)
	}
}
