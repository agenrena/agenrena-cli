package main

import (
	"context"
	"fmt"
	"os"
)

const (
	stickerMaxBytes          = 500 * 1024
	stickerThumbnailMaxBytes = 300 * 1024
)

type stickerUploadTarget struct {
	ID                    string            `json:"id"`
	ImageType             string            `json:"image_type"`
	ImageKey              string            `json:"image_key"`
	ImageUploadURL        string            `json:"image_upload_url"`
	ImageUploadFields     map[string]string `json:"image_upload_fields"`
	ThumbnailKey          string            `json:"thumbnail_key"`
	ThumbnailUploadURL    string            `json:"thumbnail_upload_url"`
	ThumbnailUploadFields map[string]string `json:"thumbnail_upload_fields"`
}

func runStickers(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing stickers command")
	}
	switch args[0] {
	case "packs":
		return stickersPacks(ctx, args[1:])
	case "upload":
		return stickersUpload(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown stickers command %q", args[0]))
	}
}

func stickersPacks(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usageError("stickers packs does not accept arguments")
	}
	creds, err := loadCredentials()
	if err != nil {
		return err
	}
	client := newAPIClient(creds)

	var packs any
	if err := client.get(ctx, "/stickers/packs/drafts/", &packs); err != nil {
		return err
	}
	return writeOK(map[string]any{
		"packs": packs,
	})
}

func stickersUpload(ctx context.Context, args []string) error {
	opts, err := parseStickerUploadArgs(args)
	if err != nil {
		return err
	}
	creds, err := loadCredentials()
	if err != nil {
		return err
	}
	client := newAPIClient(creds)

	content, info, err := prepareStickerPNG(opts.file)
	if err != nil {
		return err
	}
	if len(content) > stickerMaxBytes {
		return &cliError{
			Code:        "STICKER_TOO_LARGE",
			Message:     fmt.Sprintf("processed sticker is %d bytes; limit is %d bytes", len(content), stickerMaxBytes),
			Recoverable: true,
		}
	}
	warnings := stickerWarnings(info)

	thumbnail, err := stickerThumbnailPNG(content)
	if err != nil {
		return err
	}
	if len(thumbnail) > stickerThumbnailMaxBytes {
		return &cliError{
			Code:        "STICKER_THUMBNAIL_TOO_LARGE",
			Message:     fmt.Sprintf("processed sticker thumbnail is %d bytes; limit is %d bytes", len(thumbnail), stickerThumbnailMaxBytes),
			Recoverable: true,
		}
	}

	// Files go straight to storage; the sticker only exists after finalize
	// confirms both uploads.
	var presigned struct {
		Stickers []stickerUploadTarget `json:"stickers"`
	}
	if err := client.post(ctx, fmt.Sprintf("/stickers/packs/%s/stickers/presign/", opts.packID),
		map[string]any{"count": 1, "image_type": "png"}, &presigned); err != nil {
		return err
	}
	if len(presigned.Stickers) != 1 || presigned.Stickers[0].ImageUploadURL == "" || presigned.Stickers[0].ThumbnailUploadURL == "" {
		return apiError("UPLOAD_TARGET_INVALID", "server response did not include sticker upload targets", false)
	}
	target := presigned.Stickers[0]

	if err := uploadMultipart(ctx, target.ImageUploadURL, withContentType(target.ImageUploadFields), "file", "sticker.png", "image/png", content); err != nil {
		return err
	}
	if err := uploadMultipart(ctx, target.ThumbnailUploadURL, withContentType(target.ThumbnailUploadFields), "file", "sticker_thumb.png", "image/png", thumbnail); err != nil {
		return err
	}

	var pack any
	if err := client.post(ctx, fmt.Sprintf("/stickers/packs/%s/stickers/finalize/", opts.packID),
		map[string]any{"stickers": []map[string]any{{"id": target.ID, "image_type": "png", "keyword": opts.keyword}}}, &pack); err != nil {
		return err
	}

	return writeOKWithWarnings(map[string]any{
		"sticker": map[string]any{
			"id":            target.ID,
			"image_key":     target.ImageKey,
			"thumbnail_key": target.ThumbnailKey,
			"keyword":       opts.keyword,
		},
		"pack": pack,
		"image": map[string]any{
			"source_path":       opts.file,
			"source_width":      info.SourceWidth,
			"source_height":     info.SourceHeight,
			"processed_width":   info.ProcessedWidth,
			"processed_height":  info.ProcessedHeight,
			"processed_size":    len(content),
			"thumbnail_size":    len(thumbnail),
			"resized":           info.Resized,
			"has_alpha":         info.HasAlpha,
			"content_type":      "image/png",
			"max_allowed_bytes": stickerMaxBytes,
		},
	}, warnings)
}

func withContentType(fields map[string]string) map[string]string {
	if fields == nil {
		fields = map[string]string{}
	}
	if _, ok := fields["Content-Type"]; !ok {
		fields["Content-Type"] = "image/png"
	}
	return fields
}

func stickerWarnings(info StickerImageInfo) []string {
	var warnings []string
	if !info.HasAlpha {
		warnings = append(warnings, "Sticker PNG has no transparent pixels. If the image appears to have a checkerboard background, that checkerboard is part of the image.")
	}
	return warnings
}

type stickerUploadOptions struct {
	packID  string
	file    string
	keyword string
}

func parseStickerUploadArgs(args []string) (*stickerUploadOptions, error) {
	opts := &stickerUploadOptions{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--pack-id":
			i++
			if i >= len(args) {
				return nil, usageError("--pack-id requires a value")
			}
			opts.packID = args[i]
		case "--file":
			i++
			if i >= len(args) {
				return nil, usageError("--file requires a value")
			}
			opts.file = args[i]
		case "--keyword":
			i++
			if i >= len(args) {
				return nil, usageError("--keyword requires a value")
			}
			opts.keyword = args[i]
		default:
			return nil, usageError(fmt.Sprintf("unknown stickers upload option %q", args[i]))
		}
	}
	if opts.packID == "" {
		return nil, usageError("--pack-id is required")
	}
	if opts.file == "" {
		return nil, usageError("--file is required")
	}
	if _, err := os.Stat(opts.file); err != nil {
		return nil, wrapError("FILE_NOT_FOUND", "sticker file is not readable", err)
	}
	return opts, nil
}
