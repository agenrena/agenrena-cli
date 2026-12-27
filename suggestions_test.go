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

func TestMemoryPageRejectsBadArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"clear"}, {"get", "--all"}, {"edit"}, {"edit", "--json", "[]"}} {
		if err := runMemoryPage(context.Background(), args); err == nil {
			t.Errorf("runMemoryPage(%q) error = nil", args)
		}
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
	want := []string{
		"GET /api/agent-api/memories/page/",
		`POST /api/agent-api/memories/page/edit/ {"changes":[{"action":"remove","old_text":"pottery"}]}`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %q, want %q", got, want)
	}
}
