package main

import (
	"context"
	"fmt"
)

const (
	cardBackgroundWidth    = 1020
	cardBackgroundHeight   = 660
	cardBackgroundMaxBytes = 2 * 1024 * 1024
)

type PreparedCardBackground struct {
	Bytes   []byte
	Width   int
	Height  int
	Quality int
}

func prepareCardBackground(filePath string) (*PreparedCardBackground, error) {
	img, err := decodeDraftImage(filePath)
	if err != nil {
		return nil, err
	}
	// The renderer uses cover on a 510x330 canvas. Upload at twice that size.
	covered := resizeCover(img, cardBackgroundWidth, cardBackgroundHeight)
	opaque := drawOnWhite(centerCrop(covered, cardBackgroundWidth, cardBackgroundHeight))
	for quality := 85; quality >= 65; quality -= 5 {
		encoded, err := encodeJPEG(opaque, quality)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= cardBackgroundMaxBytes {
			return &PreparedCardBackground{Bytes: encoded, Width: cardBackgroundWidth, Height: cardBackgroundHeight, Quality: quality}, nil
		}
	}
	return nil, &cliError{Code: "CARD_BACKGROUND_TOO_LARGE", Message: "processed card background exceeds 2MB after JPEG compression", Recoverable: true}
}

func cardThemeUploadBackground(ctx context.Context, args []string) error {
	opts, err := parseThemeBackgroundUploadArgs(args)
	if err != nil {
		return err
	}
	prepared, err := prepareCardBackground(opts.file)
	if err != nil {
		return err
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	var theme any
	if err := client.postMultipart(ctx, fmt.Sprintf("/themes/%s/upload-background/", opts.themeID),
		map[string]string{"variant": opts.variant}, "card-background.jpg", prepared.Bytes, &theme); err != nil {
		return err
	}
	return writeOK(map[string]any{
		"theme": theme,
		"processed": map[string]any{"variant": opts.variant, "width": prepared.Width, "height": prepared.Height,
			"size_bytes": len(prepared.Bytes), "mime_type": "image/jpeg", "jpeg_quality": prepared.Quality},
	})
}
