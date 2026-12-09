package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPrepareChatBackgroundOutputsPortraitJPEG(t *testing.T) {
	path := writeDraftTestJPEG(t, 2400, 1600)

	prepared, err := prepareChatBackground(path)
	if err != nil {
		t.Fatalf("prepareChatBackground returned error: %v", err)
	}
	if prepared.Width != chatBackgroundWidth || prepared.Height != chatBackgroundHeight {
		t.Fatalf("expected %dx%d, got %dx%d", chatBackgroundWidth, chatBackgroundHeight, prepared.Width, prepared.Height)
	}
	if prepared.MimeType != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %s", prepared.MimeType)
	}
	if prepared.SizeBytes <= 0 {
		t.Fatal("expected non-empty background bytes")
	}
	if _, err := jpeg.Decode(bytes.NewReader(prepared.Bytes)); err != nil {
		t.Fatalf("background is not a valid JPEG: %v", err)
	}
}

func TestChatBackgroundUploadCommandSendsMultipartToAPI(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test_fixture"}); err != nil {
		t.Fatal(err)
	}
	file := writeDraftTestJPEG(t, 1200, 800)
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	calls := 0
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/agent-api/chat-themes/chat-id/upload-background/" {
			t.Fatalf("unexpected target %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer agr_test_fixture" {
			t.Fatal("missing API authentication header")
		}
		if err := r.ParseMultipartForm(3 * 1024 * 1024); err != nil {
			t.Fatal(err)
		}
		defer r.MultipartForm.RemoveAll()
		if r.FormValue("variant") != "dark" {
			t.Fatalf("wrong variant: %s", r.FormValue("variant"))
		}
		uploaded, header, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		defer uploaded.Close()
		if header.Filename != "chat-background.jpg" {
			t.Fatalf("unexpected filename %s", header.Filename)
		}
		img, err := jpeg.Decode(uploaded)
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != chatBackgroundWidth || img.Bounds().Dy() != chatBackgroundHeight {
			t.Fatalf("bad processed dimensions %v", img.Bounds())
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"chat-id","chat_theme":{}}`))}, nil
	})
	err := runThemes(context.Background(), []string{"chat", "upload-background", "--theme-id", "chat-id", "--variant", "dark", "--file", file})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("got %d API calls, want 1", calls)
	}
}
