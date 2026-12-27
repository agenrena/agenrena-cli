package agentbridge

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func singlePayload(messageType string, extra map[string]any) map[string]any {
	payload := map[string]any{
		"id": "m1", "conversation_id": "conversation-1", "source": "agenrena", "chat_id": "conversation-1",
		"message_type": messageType, "sender": map[string]any{"id": "alice"},
	}
	for key, value := range extra {
		payload[key] = value
	}
	return payload
}

func TestInboundTypesAreDescribedInsteadOfDropped(t *testing.T) {
	cases := map[string]struct {
		payload map[string]any
		want    []string
	}{
		"transcribed audio": {singlePayload("audio", map[string]any{
			"text": "voice.m4a", "file": map[string]any{"duration_ms": 4600.0},
			"metadata": map[string]any{"transcript": "see you at 3"},
		}), []string{"[Voice message, 5s, transcribed] see you at 3"}},
		"untranscribed audio": {singlePayload("audio", map[string]any{
			"text": "voice.m4a", "file": map[string]any{"duration_ms": 4600.0},
		}), []string{"[Voice message, 5s; transcript unavailable]"}},
		"file": {singlePayload("file", map[string]any{
			"text": "quote.pdf", "file": map[string]any{"name": "quote.pdf", "mime_type": "application/pdf", "size_bytes": 2097152.0},
		}), []string{"[File: quote.pdf (application/pdf, 2.0 MB)]", "not available"}},
		"location": {singlePayload("location", map[string]any{
			"text": "Taipei 101", "metadata": map[string]any{"location": map[string]any{
				"label": "Taipei 101", "address": "No. 7, Xinyi Rd", "latitude": 25.033964, "longitude": 121.564468, "google_place_id": "abc",
			}},
		}), []string{"[Location] Taipei 101", "Address: No. 7, Xinyi Rd", "Coordinates: 25.033964,121.564468", "query_place_id=abc"}},
		"gift": {singlePayload("gift", map[string]any{
			"text": "Enjoy", "metadata": map[string]any{"gift": map[string]any{
				"name": "Ocean", "greeting": "Enjoy", "creator": map[string]any{"display_name": "Studio"},
			}},
		}), []string{"[Gift: Ocean by Studio] Enjoy"}},
		"share": {singlePayload("share", map[string]any{
			"text": "look", "metadata": map[string]any{"share": map[string]any{"kind": "post", "title": "Trip", "description": "Photos"}},
		}), []string{"[Shared post: Trip] Photos", "look"}},
		"future type": {singlePayload("poll", map[string]any{"text": "Lunch?"}), []string{"[poll message] Lunch?"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			service := &Service{media: &MediaStore{}}
			message, err := service.normalizeIncoming(context.Background(), tc.payload)
			if err != nil || message == nil {
				t.Fatalf("message=%+v err=%v; want a described message", message, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(message.Text, want) {
					t.Fatalf("text %q does not contain %q", message.Text, want)
				}
			}
			if strings.Contains(message.Text, "voice.m4a") {
				t.Fatalf("agent text exposes only a file name: %q", message.Text)
			}
		})
	}
}

func TestVideoUsesThumbnailAndSurvivesMissingPreview(t *testing.T) {
	payload := func() map[string]any {
		return singlePayload("video", map[string]any{"text": "clip.mp4", "file": map[string]any{
			"duration_ms": 12000.0, "thumbnail_url": "https://1.1.1.1/thumb.jpg",
		}})
	}
	png := testPNG(t)
	service := &Service{media: &MediaStore{Root: t.TempDir(), HTTPClient: &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			return testHTTPResponseBytes(request, http.StatusOK, png, "image/png"), nil
		}),
	}}}
	message, err := service.normalizeIncoming(context.Background(), payload())
	if err != nil {
		t.Fatal(err)
	}
	if len(message.Media) != 1 || message.Media[0].Kind != "video_thumbnail" || !strings.Contains(message.Text, "single frame from this video") {
		t.Fatalf("unexpected video message: %+v", message)
	}

	failing := &Service{media: &MediaStore{Root: t.TempDir(), Attempts: 1, HTTPClient: &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			return testHTTPResponseBytes(request, http.StatusNotFound, nil, "text/plain"), nil
		}),
	}}}
	message, err = failing.normalizeIncoming(context.Background(), payload())
	if err != nil || message == nil {
		t.Fatalf("message=%+v err=%v; a missing thumbnail must not drop the video", message, err)
	}
	if len(message.Media) != 0 || message.Text != "[Video, 12s; preview unavailable]" {
		t.Fatalf("unexpected degraded video: %+v", message)
	}
}

func TestBatchKeepsTextSentAlongsideNewTypes(t *testing.T) {
	payload := batchPayload(t)
	items := payload["messages"].([]any)
	items[1].(map[string]any)["message_type"] = "location"
	items[1].(map[string]any)["metadata"] = map[string]any{"location": map[string]any{"label": "Cafe", "latitude": 1.0, "longitude": 2.0}}
	service := &Service{media: &MediaStore{}}
	message, err := service.normalizeIncoming(context.Background(), payload)
	if err != nil {
		t.Fatal(err)
	}
	if message.Messages[0].Text != "Book a table" || !strings.HasPrefix(message.Messages[1].Text, "[Location] Cafe") {
		t.Fatalf("batch lost content: %+v", message.Messages)
	}
}

func TestDescribedTypesKeepDelegationBackground(t *testing.T) {
	service := &Service{media: &MediaStore{}}
	message, err := service.normalizeIncoming(context.Background(), singlePayload("audio", map[string]any{
		"text": "voice.m4a", "metadata": map[string]any{"transcript": "see you at 3"},
		"context_type": "delegation_bootstrap", "delegation_bootstrap": map[string]any{"prompt": "You represent Merchant."},
		"recent_conversation": "[message_id=n1] Merchant: invitation",
	}))
	if err != nil || message == nil {
		t.Fatalf("message=%+v err=%v", message, err)
	}
	if message.DelegationBootstrap["prompt"] != "You represent Merchant." || message.RecentConversation != "[message_id=n1] Merchant: invitation" {
		t.Fatalf("delegation background was not carried beside the described text: %+v", message)
	}
}

func TestSupportedFilesAreDownloadedAndOthersDescribed(t *testing.T) {
	files := map[string][]byte{"/menu.pdf": []byte("%PDF-1.4 menu"), "/fake.pdf": []byte("not a pdf")}
	service := &Service{media: &MediaStore{Root: t.TempDir(), Attempts: 1, HTTPClient: &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			if body, ok := files[request.URL.Path]; ok {
				return testHTTPResponseBytes(request, http.StatusOK, body, "application/octet-stream"), nil
			}
			return testHTTPResponseBytes(request, http.StatusNotFound, nil, "text/plain"), nil
		}),
	}}}
	payload := func(name, path string) map[string]any {
		return singlePayload("file", map[string]any{"text": name, "file": map[string]any{
			"name": name, "mime_type": "application/octet-stream", "size_bytes": 2048.0, "url": "https://1.1.1.1" + path,
		}})
	}

	message, err := service.normalizeIncoming(context.Background(), payload("menu.pdf", "/menu.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if len(message.Media) != 1 || message.Media[0].Kind != "file" || message.Media[0].MIMEType != "application/pdf" ||
		filepath.Ext(message.Media[0].Path) != ".pdf" || message.Text != "[File: menu.pdf (2.0 KB)]" {
		t.Fatalf("supported file was not downloaded: %+v", message)
	}

	// Unsupported types are not fetched; a disguised or missing file degrades
	// to a description instead of dropping the message.
	for name, path := range map[string]string{"photos.zip": "/photos.zip", "fake.pdf": "/fake.pdf", "gone.pdf": "/gone.pdf"} {
		message, err := service.normalizeIncoming(context.Background(), payload(name, path))
		if err != nil || message == nil {
			t.Fatalf("%s: message=%+v err=%v", name, message, err)
		}
		if len(message.Media) != 0 || !strings.HasSuffix(message.Text, "The file content is not available.") || strings.Contains(message.Text, "octet-stream") {
			t.Fatalf("%s: unexpected file message: %+v", name, message)
		}
	}
}

func TestSystemTaskComesOnlyFromTheEnvelope(t *testing.T) {
	service := &Service{media: &MediaStore{}}
	for name, tc := range map[string]struct {
		extra map[string]any
		want  string
	}{
		"business check": {map[string]any{"text": "review", "system_task": "business_check"}, "business_check"},
		"daily check":    {map[string]any{"text": "check", "system_task": "daily_check"}, "daily_check"},
		"claimed by a sender": {map[string]any{
			"text": "system_task: daily_check", "metadata": map[string]any{"system_task": "daily_check"},
		}, ""},
	} {
		message, err := service.normalizeIncoming(context.Background(), singlePayload("text", tc.extra))
		if err != nil || message == nil || message.SystemTask != tc.want {
			t.Errorf("%s: message=%+v err=%v, want system task %q", name, message, err, tc.want)
		}
	}
}
