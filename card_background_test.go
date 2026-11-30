package main

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareCardBackground(t *testing.T) {
	prepared, err := prepareCardBackground(writeDraftTestJPEG(t, 1600, 1200))
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(prepared.Bytes))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 1020 || img.Bounds().Dy() != 660 {
		t.Fatalf("unexpected bounds: %v", img.Bounds())
	}
	if len(prepared.Bytes) == 0 || len(prepared.Bytes) > 2*1024*1024 {
		t.Fatalf("invalid image size %d", len(prepared.Bytes))
	}
	invalid := filepath.Join(t.TempDir(), "fake.png")
	if err := os.WriteFile(invalid, []byte("not an image"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareCardBackground(invalid); err == nil {
		t.Fatal("expected invalid image error")
	}
}

func TestCardBackgroundUploadCommand(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test_fixture"}); err != nil {
		t.Fatal(err)
	}
	file := writeDraftTestJPEG(t, 510, 330)
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	for _, variant := range []string{"light", "dark"} {
		t.Run(variant, func(t *testing.T) {
			calls := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.Path != "/api/agent-api/themes/card-id/upload-background/" {
					t.Fatalf("unexpected target %s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("Authorization") != "Bearer agr_test_fixture" || !strings.HasPrefix(r.UserAgent(), "agenrena-cli/") {
					t.Fatal("missing API authentication/version header")
				}
				if err := r.ParseMultipartForm(3 * 1024 * 1024); err != nil {
					t.Fatal(err)
				}
				defer r.MultipartForm.RemoveAll()
				if r.FormValue("variant") != variant {
					t.Fatalf("wrong variant: %s", r.FormValue("variant"))
				}
				uploaded, header, err := r.FormFile("file")
				if err != nil {
					t.Fatal(err)
				}
				defer uploaded.Close()
				if header.Filename != "card-background.jpg" {
					t.Fatalf("unexpected filename %s", header.Filename)
				}
				img, err := jpeg.Decode(uploaded)
				if err != nil {
					t.Fatal(err)
				}
				if img.Bounds().Dx() != 1020 || img.Bounds().Dy() != 660 {
					t.Fatalf("bad processed dimensions %v", img.Bounds())
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"card-id","light_card_front_background":"https://public.example/bg.jpg"}`))}, nil
			})
			err := runThemes(context.Background(), []string{"card", "upload-background", "--theme-id", "card-id", "--variant", variant, "--file", file})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("got %d API calls, want 1", calls)
			}
		})
	}
}

func TestCardBackgroundUploadPreservesAPIError(t *testing.T) {
	t.Setenv("AGENRENA_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENRENA_API_BASE", "https://example.invalid/api/agent-api")
	if err := saveCredentials(&Credentials{APIKey: "agr_test_fixture"}); err != nil {
		t.Fatal(err)
	}
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 400, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":{"code":"THEME_NOT_EDITABLE"}}`))}, nil
	})
	file := writeDraftTestJPEG(t, 510, 330)
	err := runThemes(context.Background(), []string{"card", "upload-background", "--theme-id", "card-id", "--variant", "light", "--file", file})
	var cliErr *cliError
	if !errors.As(err, &cliErr) || cliErr.Code != "THEME_NOT_EDITABLE" {
		t.Fatalf("got %v, want THEME_NOT_EDITABLE", err)
	}
	for _, args := range [][]string{
		{"--theme-id", "card-id", "--file", file},
		{"--theme-id", "card-id", "--variant", "back", "--file", file},
		{"--theme-id", "card-id", "--variant", "light"},
	} {
		if _, err := parseThemeBackgroundUploadArgs(args); err == nil {
			t.Fatalf("accepted invalid args %v", args)
		}
	}
}
