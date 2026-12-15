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

func TestParseBusinessOfferingSearchArgs(t *testing.T) {
	opts, err := parseBusinessOfferingSearchArgs([]string{
		"--category", "stay",
		"--state-code", "TW-HUA",
		"--city-id", "123",
		"--party-size", "2",
		"--price-max", "5000",
		"--service-period", "morning",
		"--service-period", "evening",
		"--required-tag", "romantic",
		"--preferred-tag", "quiet",
		"--latitude", "23.991100",
		"--longitude", "121.611200",
		"--page", "2",
	})
	if err != nil {
		t.Fatalf("parseBusinessOfferingSearchArgs returned error: %v", err)
	}
	if opts.category != "stay" || opts.stateCode != "TW-HUA" {
		t.Fatalf("unexpected basic options: %#v", opts)
	}
	if opts.cityID == nil || *opts.cityID != 123 {
		t.Fatalf("unexpected city id: %#v", opts.cityID)
	}
	if opts.partySize == nil || *opts.partySize != 2 {
		t.Fatalf("unexpected party size: %#v", opts.partySize)
	}
	if opts.priceMax == nil || *opts.priceMax != 5000 {
		t.Fatalf("unexpected price max: %#v", opts.priceMax)
	}
	if len(opts.servicePeriods) != 2 || len(opts.requiredTags) != 1 || len(opts.preferredTags) != 1 {
		t.Fatalf("unexpected list options: %#v", opts)
	}
	if opts.page != 2 {
		t.Fatalf("unexpected page: %d", opts.page)
	}
	body := opts.requestBody()
	if _, ok := body["tags"]; ok {
		t.Fatal("request body must not contain removed tags field")
	}
	if tags, ok := body["required_tags"].([]string); !ok || len(tags) != 1 || tags[0] != "romantic" {
		t.Fatalf("unexpected required_tags: %#v", body["required_tags"])
	}
	if tags, ok := body["preferred_tags"].([]string); !ok || len(tags) != 1 || tags[0] != "quiet" {
		t.Fatalf("unexpected preferred_tags: %#v", body["preferred_tags"])
	}
}

func TestParseBusinessOfferingSearchArgsValidation(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "category required", args: nil},
		{name: "removed kind option rejected", args: []string{"--category", "stay", "--kind", "single"}},
		{name: "removed tag option rejected", args: []string{"--category", "stay", "--tag", "romantic"}},
		{name: "old state option rejected", args: []string{"--category", "stay", "--state", "TW-HUA"}},
		{name: "coordinates paired", args: []string{"--category", "stay", "--latitude", "23.9"}},
		{name: "party size positive", args: []string{"--category", "stay", "--party-size", "0"}},
		{name: "city id positive", args: []string{"--category", "stay", "--city-id", "0"}},
		{name: "price nonnegative", args: []string{"--category", "stay", "--price-max", "-1"}},
		{name: "page positive", args: []string{"--category", "stay", "--page", "0"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseBusinessOfferingSearchArgs(test.args); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestParseBusinessOfferingSearchOptionsArgs(t *testing.T) {
	opts, err := parseBusinessOfferingSearchOptionsArgs([]string{
		"--country-code", "TW",
		"--state-code", "TW-HUA",
	})
	if err != nil {
		t.Fatalf("parseBusinessOfferingSearchOptionsArgs returned error: %v", err)
	}
	if opts.countryCode != "TW" || opts.stateCode != "TW-HUA" {
		t.Fatalf("unexpected options: %#v", opts)
	}
	if _, err := parseBusinessOfferingSearchOptionsArgs(nil); err == nil {
		t.Fatal("expected missing country code error")
	}
}

func TestParseBusinessOfferingListArgs(t *testing.T) {
	identityID, err := parseBusinessOfferingListArgs([]string{"--identity-id", "business-id"})
	if err != nil {
		t.Fatalf("parseBusinessOfferingListArgs returned error: %v", err)
	}
	if identityID != "business-id" {
		t.Fatalf("unexpected identity id: %q", identityID)
	}
}

func TestEndpointURLPreservesQuery(t *testing.T) {
	client := &APIClient{baseURL: "https://api.example.com/api/agent-api"}
	got := client.endpointURL("/business-offerings/search/?page=2")
	want := "https://api.example.com/api/agent-api/business-offerings/search/?page=2"
	if got != want {
		t.Fatalf("endpointURL() = %q, want %q", got, want)
	}
}
