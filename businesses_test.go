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

func TestRemovedBusinessOfferingsCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	// Use formerly valid commands so a missing option cannot explain the rejection.
	for _, args := range [][]string{
		{"businesses", "offerings", "search-options", "--country-code", "TW"},
		{"businesses", "offerings", "search", "--category", "stay"},
		{"businesses", "offerings", "list", "--identity-id", "22b4adcf-67e1-4da1-9d77-a7e54db3a45f"},
	} {
		t.Run(args[2], func(t *testing.T) {
			err := run(context.Background(), args)
			if err == nil {
				t.Fatalf("removed command accepted: %v", args)
			}
			got := buildErrorEnvelope(err).Error
			if got.Code != "USAGE_ERROR" || got.Message != `unknown businesses command "offerings"` {
				t.Fatalf("expected offerings to be rejected before authentication, got %s: %s", got.Code, got.Message)
			}
		})
	}
}

func TestBusinessDirectoryRejectsInvalidCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"taxonomy", "extra"}, "USAGE_ERROR"},
		{[]string{"search"}, "USAGE_ERROR"},
		{[]string{"search", "--json", "{}"}, "USAGE_ERROR"},
		{[]string{"search", "--json", "{}", "--json", "{}"}, "USAGE_ERROR"},
		{[]string{"search", "--json", "null"}, "JSON_INVALID_TYPE"},
		{[]string{"search", "--json", "[]"}, "JSON_INVALID"},
		{[]string{"search", "--json", `{"city_id":1} {}`}, "JSON_INVALID"},
	} {
		err := runBusinesses(context.Background(), tc.args)
		if err == nil || buildErrorEnvelope(err).Error.Code != tc.code {
			t.Errorf("businesses %v: got %v, want %s before authentication", tc.args, err, tc.code)
		}
	}
}

func TestBusinessDirectory(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test"}); err != nil {
		t.Fatal(err)
	}
	const taxonomy = `{"categories":{"cafe":"咖啡與甜點"},"tags":{"free_wifi":"免費 Wi-Fi","mobile_charging":"行動裝置充電"}}`
	const results = `{"results":[{"identity_id":"22b4adcf-67e1-4da1-9d77-a7e54db3a45f","name":"巷口咖啡","category":"cafe","timezone":"Asia/Taipei","opening_hours":{"monday":[["09:00","18:00"]]},"special_hours":{"2026-12-25":[]}}]}`
	const empty = `{"results":[]}`
	const denied = `{"error":{"code":"AGENT_PERMISSION_DENIED","params":{"required_permission":"directory.read"}}}`
	for _, tc := range []struct {
		name, command, filters string
		status                 int
		response               string
	}{
		{"taxonomy", "taxonomy", "", 200, taxonomy},
		{"district and tags", "search", `{"query":"適合閱讀的咖啡廳","state_code":"TW-TPE","district":"大安區","category":"cafe","tags":["free_wifi","mobile_charging"]}`, 200, results},
		{"nearby", "search", `{"query":"早餐","latitude":25.03,"longitude":121.54,"radius_km":2,"limit":5}`, 200, results},
		{"empty results", "search", `{"query":"咖啡"}`, 200, empty},
		{"large city ID", "search", `{"city_id":9007199254740993}`, 200, empty},
		{"taxonomy denied", "taxonomy", "", 403, denied},
		{"search denied", "search", `{"query":"咖啡"}`, 403, denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"businesses", tc.command}
			method := http.MethodGet
			if tc.command == "search" {
				method = http.MethodPost
				args = append(args, "--json", tc.filters)
			}
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			calls := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != method || r.URL.RequestURI() != "/api/agent-api/businesses/"+tc.command+"/" || r.Header.Get("Authorization") != "Bearer agr_test" {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				}
				if tc.command == "search" {
					// Compare the actual JSON numbers without rounding either side.
					var got, want map[string]json.RawMessage
					if err := json.Unmarshal([]byte(tc.filters), &want); err != nil {
						t.Fatal(err)
					}
					if r.Body == nil || json.NewDecoder(r.Body).Decode(&got) != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("unexpected search body: %s, want %s", got, tc.filters)
					}
				} else if r.Body != nil {
					t.Fatal("unexpected taxonomy body")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			checkBusinessCommand(t, args, tc.status, tc.response)
			if calls != 1 {
				t.Fatalf("got %d requests, want 1", calls)
			}
		})
	}
}

func TestBusinessKnowledgeRejectsInvalidCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	for _, args := range [][]string{
		nil, {"get", "--identity-id", "other"}, {"update"}, {"delete"},
		{"update", "--json", "{}"},
		{"update", "--json", `{"knowledge":null}`},
		{"update", "--json", `{"knowledge":123}`},
		{"update", "--json", `{"summary":"overwrite"}`},
		{"update", "--json", `{"opening_hours":{}}`},
		{"update", "--json", `{"special_hours":{}}`},
		{"update", "--json", `{"knowledge":"hello","opening_hours":{"monday":[]}}`},
		{"update", "--json", `{"knowledge":"hello","special_hours":{}}`},
		{"update", "--json", `{"knowledge":"hello","identity_id":"other"}`},
	} {
		err := runBusinessKnowledge(context.Background(), args)
		if err == nil || buildErrorEnvelope(err).Error.Code != "USAGE_ERROR" {
			t.Errorf("businesses knowledge %v: got %v, want USAGE_ERROR before authentication", args, err)
		}
	}
}

func TestBusinessKnowledgeCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test"}); err != nil {
		t.Fatal(err)
	}
	const document = `{"knowledge":"提供 Wi-Fi","summary":"咖啡廳","opening_hours":{"monday":[["09:00","18:00"]]},"special_hours":{"2026-12-25":[]}}`
	const denied = `{"error":{"code":"AGENT_PERMISSION_DENIED"}}`
	for _, tc := range []struct {
		name, method, knowledge string
		status                  int
		response                string
	}{
		{"read", http.MethodGet, "", 200, document},
		{"update", http.MethodPatch, "提供 Wi-Fi", 200, document},
		{"write only", http.MethodPatch, "## 服務\n提供 Wi-Fi\n", 200, `{"updated":true}`},
		{"clear", http.MethodPatch, "", 200, `{"updated":true}`},
		{"read denied", http.MethodGet, "", 403, denied},
		{"write denied", http.MethodPatch, "提供 Wi-Fi", 403, denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"businesses", "knowledge", "get"}
			if tc.method == http.MethodPatch {
				body, err := json.Marshal(map[string]string{"knowledge": tc.knowledge})
				if err != nil {
					t.Fatal(err)
				}
				args = []string{"businesses", "knowledge", "update", "--json", string(body)}
			}
			calls := 0
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != tc.method || r.URL.RequestURI() != "/api/agent-api/businesses/me/knowledge/" || r.Header.Get("Authorization") != "Bearer agr_test" {
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
				}
				if tc.method == http.MethodGet {
					if r.Body != nil {
						t.Fatal("GET must not send a body")
					}
				} else {
					var body map[string]any
					if r.Body == nil || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["knowledge"] != tc.knowledge {
						t.Fatalf("unexpected PATCH body: %#v", body)
					}
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})

			checkBusinessCommand(t, args, tc.status, tc.response)
			if calls != 1 {
				t.Fatalf("got %d requests, want 1", calls)
			}
		})
	}
}

func checkBusinessCommand(t *testing.T, args []string, status int, response string) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout := os.Stdout
	defer func() { os.Stdout = stdout }()
	os.Stdout = out
	err = run(context.Background(), args)
	if status == http.StatusForbidden {
		if err == nil || buildErrorEnvelope(err).Error.Code != "AGENT_PERMISSION_DENIED" {
			t.Fatalf("got %v, want AGENT_PERMISSION_DENIED", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	var got okEnvelope
	var want any
	if err := json.NewDecoder(out).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(response), &want); err != nil {
		t.Fatal(err)
	}
	if !got.OK || !reflect.DeepEqual(got.Data, want) {
		t.Fatalf("unexpected command response: %#v", got)
	}
}

func TestEndpointURLPreservesQuery(t *testing.T) {
	client := &APIClient{baseURL: "https://api.example.com/api/agent-api"}
	got := client.endpointURL("/plans/?page=2")
	want := "https://api.example.com/api/agent-api/plans/?page=2"
	if got != want {
		t.Fatalf("endpointURL() = %q, want %q", got, want)
	}
}

func TestBusinessListCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test"}); err != nil {
		t.Fatal(err)
	}
	const lists = `{"lists":[{"list_id":"abc","name":"親子友善","author":"小安","business_count":31}]}`
	const page = `{"list":{"name":"親子友善"},"total":31,"offset":0,"next_offset":30,"results":[{"identity_id":"shop","name":"咖啡","note":"二樓","can_inquire":false}]}`
	const denied = `{"error":{"code":"AGENT_PERMISSION_DENIED","params":{"required_permission":"directory.read"}}}`
	for _, tc := range []struct {
		command, path, input string
		status               int
		response             string
	}{
		{"businesses saved", "saved", "", 200, `{"total":0,"results":[],"next_offset":null}`},
		{"businesses saved", "saved", `{}`, 200, `{"total":1,"results":[{"note":"私人備註","can_inquire":false}]}`},
		{"list_saved_businesses", "saved", `{"offset":30,"latitude":25.03,"longitude":121.54}`, 200, `{"results":[]}`},
		{"businesses saved", "saved", `{}`, 403, `{"error":{"code":"AGENT_PERMISSION_DENIED","params":{"required_permission":"saved_businesses.read"}}}`},
		{"businesses lists search", "lists/search", `{"query":"小安 親子"}`, 200, lists},
		{"search_business_lists", "lists/search", `{"query":"親子"}`, 200, lists},
		{"businesses lists get", "lists/get", `{"list_id":"abc","latitude":25.03,"longitude":121.54}`, 200, page},
		{"read_business_list", "lists/get", `{"url":"https://app.example/s/list/abc/","offset":30}`, 200, `{"total":31,"offset":30,"next_offset":null,"results":[{"can_inquire":true}]}`},
		{"businesses lists get", "lists/get", `{"list_id":"abc"}`, 403, denied},
	} {
		t.Run(tc.command, func(t *testing.T) {
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			args := strings.Fields(tc.command)
			if tc.input != "" {
				args = append(args, "--json", tc.input)
			} else {
				tc.input = "{}"
			}
			calls := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "POST" || r.URL.String() != "https://example.invalid/api/agent-api/businesses/"+tc.path+"/" || r.Header.Get("Authorization") != "Bearer agr_test" {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				}
				var got, want map[string]json.RawMessage
				if json.Unmarshal([]byte(tc.input), &want) != nil || r.Body == nil || json.NewDecoder(r.Body).Decode(&got) != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("unexpected body %s, want %s", got, tc.input)
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			checkBusinessCommand(t, args, tc.status, tc.response)
			if calls != 1 {
				t.Fatalf("got %d requests", calls)
			}
		})
	}
}

func TestBusinessListUsage(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	for _, args := range [][]string{
		{"businesses", "lists"}, {"businesses", "lists", "delete"}, {"businesses", "lists", "search"},
		{"businesses", "saved", "--json", `{"owner_identity_id":"other"}`},
		{"list_saved_businesses", "--json", `{"list_id":"x"}`},
		{"list_saved_businesses", "--json", `{"latitude":25}`},
		{"read_business_list", "--json", `{"list_id":"x","url":"https://example.com"}`},
		{"search_business_lists", "--json", "{}"}, {"read_business_list", "--json", "{}"},
	} {
		if err := run(context.Background(), args); err == nil || buildErrorEnvelope(err).Error.Code != "USAGE_ERROR" {
			t.Errorf("expected usage error before authentication for %v, got %v", args, err)
		}
	}
}
