package agentbridge

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDocumentReplyUploadsFirstAndUsesStableIDs(t *testing.T) {
	route, _ := EncodeRoute(Route{ConversationID: "chat"})
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	params := SendParams{Route: route, ClientMessageID: "op", ReplyTo: "question", Text: "Reports", Format: "markdown",
		Media: []SendMedia{{Kind: "file", Path: path, Name: "報價.txt"}, {Kind: "file", Path: path}}}
	var sent []map[string]any
	uploads := 0
	fail := false
	client := &APIClient{BaseURL: "https://api.example", APIKey: "key", MaxAttempts: 1, HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "api.example/channels/messages/files/presign/":
			body := decodeTestJSONBody(t, r.Body)
			if r.Method != "POST" || body["name"] != []string{"報價.txt", "report.txt"}[uploads%2] || body["size_bytes"] != float64(5) || body["kind"] != "file" || r.Header.Get("Authorization") != "Bearer key" {
				t.Fatalf("presign %+v", body)
			}
			return testJSONResponse(r, 200, map[string]any{"id": fmt.Sprintf("doc-%d", uploads+1), "upload_url": "https://upload.example/object", "headers": map[string]string{
				"Content-Type": "application/octet-stream", "Content-Disposition": "attachment; filename*=UTF-8''document.txt", "If-None-Match": "*",
			}}), nil
		case "upload.example/object":
			data, _ := io.ReadAll(r.Body)
			if r.Method != "PUT" || r.Header.Get("Authorization") != "" || r.Header.Get("If-None-Match") != "*" || r.Header.Get("Content-Disposition") != "attachment; filename*=UTF-8''document.txt" || r.Header.Get("Content-Type") != "application/octet-stream" || string(data) != "hello" || r.ContentLength != 5 {
				t.Fatalf("unexpected upload %v", r.Header)
			}
			uploads++
			return testHTTPResponse(r, 204, "", ""), nil
		case "api.example/channels/messages/send/":
			if uploads%2 != 0 || uploads == 0 {
				t.Fatal("message sent before all documents uploaded")
			}
			body := decodeTestJSONBody(t, r.Body)
			sent = append(sent, body)
			if fail && len(sent) == 3 {
				return testHTTPResponse(r, 400, `{"error":{"code":"CHAT_FILE_INVALID"}}`, "application/json"), nil
			}
			return testJSONResponse(r, 200, map[string]any{"message_id": fmt.Sprintf("sent-%d", len(sent))}), nil
		default:
			t.Fatalf("unexpected request %v", r.URL)
			return nil, nil
		}
	})}}
	result, err := client.SendMessage(context.Background(), params)
	if err != nil || !reflect.DeepEqual(result.MessageIDs, []string{"sent-1", "sent-2", "sent-3"}) || result.MessageID != "sent-3" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if sent[0]["text"] != "Reports" || sent[0]["reply_to_message_id"] != "question" || sent[0]["message_id"] != "op" {
		t.Fatal(sent[0])
	}
	for i := 1; i <= 2; i++ {
		body := sent[i]
		if body["message_type"] != "file" || body["file_id"] != fmt.Sprintf("doc-%d", i) || body["message_id"] != derivedClientMessageID("op", fmt.Sprintf("file-%d", i)) || body["text"] != nil || body["reply_to_message_id"] != nil || body["text_format"] != nil {
			t.Fatal(body)
		}
	}
	previous := sent
	sent = nil
	fail = true
	_, err = client.SendMessage(context.Background(), params)
	rpc, ok := err.(*RPCError)
	if !ok || !reflect.DeepEqual(rpc.Fields, map[string]any{"failedPart": "file-2", "deliveredMessageIds": []string{"sent-1", "sent-2"}}) {
		t.Fatalf("partial error: %#v", err)
	}
	for i := range sent {
		if sent[i]["message_id"] != previous[i]["message_id"] {
			t.Fatal("unstable id")
		}
	}
}

func TestDocumentValidation(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"empty.txt": "", "fake.pdf": "abc", "bad.csv": "a\x00b", "bad.json": "oops", "private.zip": "archive", "program.exe": "bin", "fake.docx": "PK\x03\x04", "fake.xlsx": "not a workbook"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDocument(path, name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	path := filepath.Join(dir, "empty.txt")
	if err := os.Truncate(path, maxDocumentBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDocument(path, "empty.txt"); err == nil {
		t.Fatal("accepted oversized document")
	}
	for ext, part := range map[string]string{"pptx": "ppt/presentation.xml", "docx": "word/document.xml", "xlsx": "xl/workbook.xml"} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		if _, err := w.Create(part); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		name := "Test." + ext
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDocument(path, name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLocationAndFileChannelValidation(t *testing.T) {
	var sent map[string]any
	client := &APIClient{BaseURL: "https://api.example", HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if sent != nil || r.URL.Path != "/channels/messages/send/" {
			t.Fatalf("unexpected request: %s", r.URL)
		}
		sent = decodeTestJSONBody(t, r.Body)
		return testJSONResponse(r, 200, map[string]string{"message_id": "pin-1"}), nil
	})}}
	route, _ := EncodeRoute(Route{ConversationID: "chat"})
	pin := map[string]any{"latitude": 0.0, "longitude": -180.0, "label": "Pin", "address": "Street", "google_place_id": "place"}
	result, err := client.SendMessage(context.Background(), SendParams{Route: route, ReplyTo: "question", Location: pin})
	if err != nil || result.MessageID != "pin-1" || result.ClientMessageID == "" || sent["message_type"] != "location" || sent["reply_to_message_id"] != "question" || !reflect.DeepEqual(sent["location"], pin) {
		t.Fatalf("%+v %v %v", result, sent, err)
	}
	for _, bad := range []map[string]any{
		{}, {"latitude": 0.0}, {"latitude": 91.0, "longitude": 0.0}, {"latitude": 0.0, "longitude": 181.0},
		{"latitude": math.NaN(), "longitude": 0.0}, {"latitude": 0.0, "longitude": math.Inf(1)},
		{"latitude": 0.0, "longitude": 0.0, "label": strings.Repeat("店", 201)},
		{"latitude": 0.0, "longitude": 0.0, "google_place_id": " "}, {"latitude": 0.0, "longitude": 0.0, "url": "https://example.org"},
	} {
		if _, err := client.SendMessage(context.Background(), SendParams{Route: route, Location: bad}); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, params := range []SendParams{
		{Text: "no caption", Location: pin}, {Format: "markdown", Location: pin}, {Location: pin, Showcase: map[string]any{}},
		{Location: pin, InputRequest: map[string]any{}}, {Location: pin, Media: []SendMedia{{Path: "x"}}},
		{Media: []SendMedia{{Kind: "file", URL: "https://example.org/file.pdf"}}},
	} {
		params.Route = route
		if _, err := client.SendMessage(context.Background(), params); err == nil {
			t.Errorf("accepted %+v", params)
		}
	}
	for _, r := range []Route{{Source: "line", ChatID: "c", ConversationID: "c"}, {Source: "agenrena", ChatID: "discovery_inquiry:123"}, {Source: "telegram", ChatID: "c"}} {
		raw, _ := EncodeRoute(r)
		for _, params := range []SendParams{{Route: raw, Location: pin}, {Route: raw, Media: []SendMedia{{Kind: "file", Path: "/file.pdf"}}}} {
			if _, err := client.SendMessage(context.Background(), params); err == nil {
				t.Errorf("accepted %+v", r)
			}
		}
	}
}

func TestServiceChecksWebChatBeforeReadingFiles(t *testing.T) {
	route, _ := EncodeRoute(Route{Source: "agenrena", ChatID: "chat", ConversationID: "chat"})
	service := NewService(Config{})
	service.initialized = true
	service.api = &APIClient{HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatal("restricted request reached the network")
		return nil, nil
	})}}
	for _, caps := range []map[string]any{nil, {"channel": "web (anonymous visitor)", "supported_reply_types": []any{"text", "image"}}} {
		service.rememberReplyTypes(&IncomingMessage{Route: route, Capabilities: caps})
		for _, params := range []SendParams{
			{Route: route, Location: map[string]any{"latitude": 0.0, "longitude": 0.0}},
			{Route: route, Media: []SendMedia{{Kind: "file", Path: "does-not-exist"}}},
		} {
			_, err := service.Send(context.Background(), params)
			if rpc, ok := err.(*RPCError); !ok || rpc.Code != "CHANNEL_MESSAGE_TYPE_UNSUPPORTED" {
				t.Fatalf("wrong channel check: %v", err)
			}
		}
	}
}

func TestDocumentUploadRejectsRedirectBeforePublishingReply(t *testing.T) {
	route, _ := EncodeRoute(Route{ConversationID: "conversation"})
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	requests := 0
	client := &APIClient{BaseURL: "https://api.example", MaxAttempts: 1, HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		switch r.URL.Path {
		case "/channels/messages/files/presign/":
			return testJSONResponse(r, 200, map[string]any{"id": "file", "upload_url": "https://storage.example/file?secret=private", "headers": map[string]string{"Content-Type": "application/octet-stream", "Content-Disposition": "attachment", "If-None-Match": "*"}}), nil
		case "/file":
			resp := testHTTPResponse(r, 307, "", "")
			resp.Header.Set("Location", "https://other.example/leak")
			return resp, nil
		default:
			t.Fatalf("unexpected request %v", r.URL)
			return nil, nil
		}
	})}}
	_, err := client.SendMessage(context.Background(), SendParams{Route: route, Text: "report", Media: []SendMedia{{Kind: "file", Path: path}}})
	if err == nil || strings.Contains(err.Error(), "secret") || requests != 2 {
		t.Fatalf("requests=%d err=%v", requests, err)
	}
}
