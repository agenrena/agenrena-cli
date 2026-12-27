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

func TestParseSuggestionSendArgs(t *testing.T) {
	text, err := parseSuggestionSendArgs([]string{"--text", " 這週六有陶藝課 "})
	if err != nil || text != "這週六有陶藝課" {
		t.Fatalf("text = %q, err = %v", text, err)
	}
	for _, args := range [][]string{nil, {"--text"}, {"--text", " "}, {"--text", "a", "--text", "b"}, {"--id", "a"}} {
		if _, err := parseSuggestionSendArgs(args); err == nil {
			t.Errorf("parseSuggestionSendArgs(%q) error = nil", args)
		}
	}
}

func TestMemoryPageRejectsBadArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"clear"}, {"get", "--all"}, {"edit"}, {"edit", "--json", "[]"}} {
		if err := runMemoryPage(context.Background(), args); err == nil {
			t.Errorf("runMemoryPage(%q) error = nil", args)
		}
	}
}

func TestBusinessSuggestionBody(t *testing.T) {
	raw := `{"check_id":"run","changes":[],"suggestions":[{"target":"knowledge","text":"補資料。\n\n本店提供＿張兒童椅。"}]}`
	body, err := suggestionBody([]string{"--json", raw})
	if err != nil || body["check_id"] != "run" || len(body["suggestions"].([]any)) != 1 {
		t.Fatal(body, err)
	}
	item := body["suggestions"].([]any)[0]
	if !reflect.DeepEqual(item, map[string]any{"target": "knowledge", "text": "補資料。\n\n本店提供＿張兒童椅。"}) {
		t.Fatal(item)
	}
	if _, err := suggestionBody([]string{"--json", `{"changes":[]}`}); err == nil {
		t.Fatal("missing check_id")
	}
	personal, err := suggestionBody([]string{"--text", "hello"})
	if err != nil || personal["text"] != "hello" {
		t.Fatal(personal, err)
	}
}

func TestDailyCheckAPIContracts(t *testing.T) {
	var got []string
	client := &APIClient{
		baseURL: "https://api.example.com/api/agent-api", apiKey: "agr_test",
		httpClient: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			body := ""
			if request.Body != nil {
				var value any
				if err := json.NewDecoder(request.Body).Decode(&value); err != nil {
					t.Error(err)
				}
				encoded, _ := json.Marshal(value)
				body = " " + string(encoded)
			}
			got = append(got, request.Method+" "+request.URL.Path+body)
			return &http.Response{
				StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		})},
	}
	ctx := context.Background()
	edit := map[string]any{"changes": []any{map[string]any{"action": "remove", "old_text": "pottery"}}}
	if _, err := memoryPageGetRequest(ctx, client); err != nil {
		t.Fatal(err)
	}
	if _, err := memoryPageEditRequest(ctx, client, edit); err != nil {
		t.Fatal(err)
	}
	if _, err := suggestionSendRequest(ctx, client, map[string]any{"text": "hello"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /api/agent-api/memories/page/",
		`POST /api/agent-api/memories/page/edit/ {"changes":[{"action":"remove","old_text":"pottery"}]}`,
		`POST /api/agent-api/suggestions/ {"text":"hello"}`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %q, want %q", got, want)
	}
}
