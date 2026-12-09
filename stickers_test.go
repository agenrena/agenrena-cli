package main

import (
	"context"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestStickerUploadPresignsUploadsBothFilesThenFinalizes(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test_fixture"}); err != nil {
		t.Fatal(err)
	}
	file := writeTransparentTestPNG(t, 600, 600)
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	var steps []string
	respond := func(body string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "example.invalid/api/agent-api/stickers/packs/pack-id/stickers/presign/":
			steps = append(steps, "presign")
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["count"] != float64(1) || body["image_type"] != "png" {
				t.Fatalf("unexpected presign body %v", body)
			}
			return respond(`{"stickers":[{"id":"sticker-id","image_type":"png",
				"image_key":"stickers/pack-id/sticker-id.png","image_upload_url":"https://bucket.invalid/image","image_upload_fields":{"key":"k1"},
				"thumbnail_key":"stickers/pack-id/sticker-id_thumb.png","thumbnail_upload_url":"https://bucket.invalid/thumb","thumbnail_upload_fields":{"key":"k2"}}]}`)
		case "bucket.invalid/image", "bucket.invalid/thumb":
			steps = append(steps, r.URL.Path)
			if r.Header.Get("Authorization") != "" {
				t.Fatal("storage upload must not carry the API key")
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			defer r.MultipartForm.RemoveAll()
			if r.FormValue("Content-Type") != "image/png" {
				t.Fatalf("missing Content-Type field for %s", r.URL.Path)
			}
			uploaded, _, err := r.FormFile("file")
			if err != nil {
				t.Fatal(err)
			}
			defer uploaded.Close()
			img, err := png.Decode(uploaded)
			if err != nil {
				t.Fatal(err)
			}
			want := stickerSize
			if r.URL.Path == "/thumb" {
				want = stickerThumbnailSize
			}
			if img.Bounds().Dx() != want || img.Bounds().Dy() != want {
				t.Fatalf("%s: got %v, want %dx%d", r.URL.Path, img.Bounds(), want, want)
			}
			return &http.Response{StatusCode: 204, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
		case "example.invalid/api/agent-api/stickers/packs/pack-id/stickers/finalize/":
			steps = append(steps, "finalize")
			var body struct {
				Stickers []map[string]string `json:"stickers"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body.Stickers) != 1 || body.Stickers[0]["id"] != "sticker-id" || body.Stickers[0]["image_type"] != "png" || body.Stickers[0]["keyword"] != "happy" {
				t.Fatalf("unexpected finalize body %v", body)
			}
			return respond(`{"id":"pack-id","stickers":[]}`)
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		return nil, nil
	})

	err := runStickers(context.Background(), []string{"upload", "--pack-id", "pack-id", "--file", file, "--keyword", "happy"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(steps, ",") != "presign,/image,/thumb,finalize" {
		t.Fatalf("unexpected request order %v", steps)
	}
}
