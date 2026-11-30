package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCardThemeCommunicationWrappedAndBareFiles(t *testing.T) {
	raw, err := os.ReadFile("testdata/communication-card.json")
	if err != nil {
		t.Fatal(err)
	}
	var wrapped map[string]any
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		t.Fatal(err)
	}
	design := wrapped["card_theme"]
	bare, err := json.Marshal(design)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		input []byte
		want  map[string]any
	}{
		{"wrapped", raw, wrapped}, {"bare", bare, map[string]any{"card_theme": design}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "card.json")
			if err := os.WriteFile(file, tc.input, 0600); err != nil {
				t.Fatal(err)
			}
			body, err := loadCardThemeUpdateBody(file)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(body, tc.want) {
				t.Fatalf("design changed: got %#v, want %#v", body, tc.want)
			}
		})
	}
}

func TestCardThemeCommandsPreserveCommunicationBindings(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test_fixture"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/communication-card.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	requests := 0
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		response := `[{"id":"draft","card_theme":{"card_type":"communication"}}]`
		if requests == 1 {
			if r.Method != http.MethodGet || r.URL.Path != "/api/agent-api/themes/drafts/" {
				t.Fatalf("unexpected draft request: %s %s", r.Method, r.URL.Path)
			}
		} else {
			if r.Method != http.MethodPatch || r.URL.Path != "/api/agent-api/themes/draft/" {
				t.Fatalf("unexpected update request: %s %s", r.Method, r.URL.Path)
			}
			var got map[string]any
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("uploaded design changed: %#v", got)
			}
			response = `{"id":"draft"}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	if err := runThemes(context.Background(), []string{"card", "drafts"}); err != nil {
		t.Fatal(err)
	}
	if err := runThemes(context.Background(), []string{"card", "update", "--theme-id", "draft", "--theme-file", "testdata/communication-card.json"}); err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("made %d requests, want 2", requests)
	}
}
