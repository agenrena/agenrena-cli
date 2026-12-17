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

	"github.com/agenrena/agenrena-cli/internal/buildinfo"
)

const (
	testSpaceID = "11111111-1111-1111-1111-111111111111"
	testNoteID  = "22222222-2222-2222-2222-222222222222"
)

func TestRunSpacesRejectsMissingAndUnknownCommands(t *testing.T) {
	commands := []func(context.Context, []string) error{
		runSpaces,
		runSpacePosts,
		runSpaceNotes,
	}
	for _, command := range commands {
		if err := command(context.Background(), nil); err == nil {
			t.Fatal("missing command error = nil")
		}
		if err := command(context.Background(), []string{"unknown"}); err == nil {
			t.Fatal("unknown command error = nil")
		}
	}
}

func TestParseSpaceIDArgs(t *testing.T) {
	spaceID, err := parseSpaceIDArgs([]string{"--space-id", testSpaceID}, "get")
	if err != nil {
		t.Fatalf("parseSpaceIDArgs() error = %v", err)
	}
	if spaceID != testSpaceID {
		t.Errorf("space ID = %q, want %q", spaceID, testSpaceID)
	}

	invalid := [][]string{
		nil,
		{"--space-id", "not-a-uuid"},
		{"--space-id", "../agents/me"},
		{"--space-id", testSpaceID, "--space-id", testSpaceID},
		{"--unknown", "value"},
	}
	for _, args := range invalid {
		if _, err := parseSpaceIDArgs(args, "get"); err == nil {
			t.Errorf("parseSpaceIDArgs(%#v) error = nil", args)
		}
	}
}

func TestParseSpacePostsListArgsAndEndpoint(t *testing.T) {
	opts, err := parseSpacePostsListArgs([]string{
		"--space-id", testSpaceID,
		"--after", "2026-08-11T10:20:30+08:00",
		"--cursor", "opaque+cursor=",
	})
	if err != nil {
		t.Fatalf("parseSpacePostsListArgs() error = %v", err)
	}
	wantEndpoint := "/spaces/" + testSpaceID + "/posts/?after=2026-08-11T10%3A20%3A30%2B08%3A00&cursor=opaque%2Bcursor%3D"
	if got := opts.endpoint(); got != wantEndpoint {
		t.Errorf("endpoint() = %q, want %q", got, wantEndpoint)
	}

	invalid := [][]string{
		nil,
		{"--space-id", testSpaceID, "--after", "not-a-datetime"},
		{"--space-id", testSpaceID, "--cursor", ""},
		{"--space-id", testSpaceID, "--cursor", "one", "--cursor", "two"},
		{"--space-id", testSpaceID, "--unknown", "value"},
	}
	for _, args := range invalid {
		if _, err := parseSpacePostsListArgs(args); err == nil {
			t.Errorf("parseSpacePostsListArgs(%#v) error = nil", args)
		}
	}
}

func TestRemovedCommands(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"spaces", "knowledge", "get", "--space-id", testSpaceID}, `unknown spaces command "knowledge"`},
		{[]string{"users", "search", "--query", "music"}, `unknown command "users"`},
	} {
		err := run(context.Background(), tc.args)
		if err == nil {
			t.Fatalf("removed command accepted: %v", tc.args)
		}
		if got := buildErrorEnvelope(err).Error; got.Code != "USAGE_ERROR" || got.Message != tc.want {
			t.Errorf("%v: got %s %q, want USAGE_ERROR %q", tc.args, got.Code, got.Message, tc.want)
		}
	}
}

func TestSpaceNotesRejectInvalidArguments(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	for _, args := range [][]string{
		{"list"},
		{"list", "--space-id", "invalid"},
		{"list", "--space-id", testSpaceID, "--space-id", testSpaceID},
		{"list", "--space-id", testSpaceID, "--cursor"},
		{"list", "--space-id", testSpaceID, "--cursor", " "},
		{"list", "--space-id", testSpaceID, "--cursor", "a", "--cursor", "b"},
		{"list", "--space-id", testSpaceID, "--note-id", testNoteID},
		{"list", "--space-id", testSpaceID, "--after", "2026-08-11T10:20:30+08:00"},
		{"get", "--space-id", testSpaceID},
		{"get", "--note-id", testNoteID},
		{"get", "--space-id", testSpaceID, "--note-id", "../other"},
		{"get", "--space-id", testSpaceID, "--note-id", testNoteID, "--cursor", "x"},
		{"get", "--space-id", testSpaceID, "--note-id", testNoteID, "--note-id", testNoteID},
		{"create", "--space-id", testSpaceID},
		{"update", "--space-id", testSpaceID, "--note-id", testNoteID},
		{"delete", "--space-id", testSpaceID, "--note-id", testNoteID},
	} {
		err := runSpaceNotes(context.Background(), args)
		if err == nil || buildErrorEnvelope(err).Error.Code != "USAGE_ERROR" {
			t.Errorf("spaces notes %v: got %v, want USAGE_ERROR", args, err)
		}
	}
}

func TestSpaceAPIContracts(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test"}); err != nil {
		t.Fatal(err)
	}
	const root = "/api/agent-api/spaces/"
	const space = root + testSpaceID + "/"
	const page = `{"next":null,"previous":null,"results":[]}`
	const notes = `{"next":"https://example.invalid` + space + `notes/?cursor=opaque%2Bcursor%3D","previous":null,"can_create":false,"results":[{"id":"` + testNoteID + `","title":"Rules"}]}`
	const note = `{"id":"` + testNoteID + `","title":"Rules","text":"Welcome","images":[{"url":"https://example.invalid/photo"}],"can_edit":false}`
	for _, tc := range []struct {
		args               []string
		uri, key, response string
	}{
		{[]string{"list"}, root, "spaces", `[]`},
		{[]string{"get", "--space-id", testSpaceID}, space, "space", `{"id":"` + testSpaceID + `"}`},
		{[]string{"posts", "list", "--space-id", testSpaceID, "--after", "2026-08-11T10:20:30+08:00", "--cursor", "opaque+cursor="}, space + "posts/?after=2026-08-11T10%3A20%3A30%2B08%3A00&cursor=opaque%2Bcursor%3D", "posts", page},
		{[]string{"notes", "list", "--space-id", testSpaceID}, space + "notes/", "notes", notes},
		{[]string{"notes", "list", "--cursor", "opaque+cursor=", "--space-id", testSpaceID}, space + "notes/?cursor=opaque%2Bcursor%3D", "notes", page},
		{[]string{"notes", "get", "--space-id", testSpaceID, "--note-id", testNoteID}, space + "notes/" + testNoteID + "/", "note", note},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			calls := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodGet || r.URL.RequestURI() != tc.uri || r.Body != nil {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				}
				if r.Header.Get("Authorization") != "Bearer agr_test" || r.Header.Get("User-Agent") != "agenrena-cli/"+buildinfo.Version {
					t.Error("missing or incorrect authorization or user agent")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			out, err := os.CreateTemp(t.TempDir(), "stdout")
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			stdout := os.Stdout
			defer func() { os.Stdout = stdout }()
			os.Stdout = out
			if err := run(context.Background(), append([]string{"spaces"}, tc.args...)); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("got %d requests, want 1", calls)
			}
			if _, err := out.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			var got okEnvelope
			var want any
			if err := json.NewDecoder(out).Decode(&got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.response), &want); err != nil {
				t.Fatal(err)
			}
			if !got.OK || !reflect.DeepEqual(got.Data, map[string]any{tc.key: want}) {
				t.Fatalf("unexpected response: %#v", got)
			}
		})
	}
}
