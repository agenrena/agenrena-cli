package agentbridge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxDocumentBytes = 10_000_000

type outboundDocument struct {
	name string
	data []byte
}

func invalidDocument(reason string) error {
	return bridgeError("MEDIA_INVALID", reason, false)
}

// ReadDocument snapshots a regular local file. The runtime checks the workspace
// boundary before calling this and stages the snapshot for durable retries.
func ReadDocument(path, name string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, invalidDocument("file path must be absolute")
	}
	if name == "" || name != strings.TrimSpace(name) || strings.HasPrefix(name, ".") ||
		utf8.RuneCountInString(name) > 255 || strings.ContainsAny(name, "/\\") ||
		strings.IndexFunc(name, func(r rune) bool { return unicode.Is(unicode.C, r) }) >= 0 {
		return nil, invalidDocument("invalid attachment name")
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !strings.EqualFold(filepath.Ext(path), ext) {
		return nil, invalidDocument("attachment extension must match the local file")
	}
	if _, _, ok := inboundFileType(name); !ok {
		return nil, invalidDocument("allowed documents: PDF, DOCX, XLSX, PPTX, CSV, TXT, MD and JSON")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxDocumentBytes {
		return nil, invalidDocument("attachment must be a regular file of 1 to 10000000 bytes")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, invalidDocument("cannot open attachment")
	}
	defer file.Close()
	if current, err := file.Stat(); err != nil || !os.SameFile(info, current) {
		return nil, invalidDocument("attachment changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxDocumentBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, invalidDocument("cannot read attachment or its size changed")
	}
	if !validDocument(name, ext, data) {
		return nil, invalidDocument("file content does not match its document type")
	}
	return data, nil
}

func validDocument(name, ext string, data []byte) bool {
	switch ext {
	case ".docx", ".xlsx", ".pptx":
		// Check the Office package without decompressing untrusted content.
		part := map[string]string{".docx": "word/document.xml", ".xlsx": "xl/workbook.xml", ".pptx": "ppt/presentation.xml"}[ext]
		reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return false
		}
		for _, entry := range reader.File {
			if entry.Name == part {
				return true
			}
		}
		return false
	case ".json":
		return json.Valid(data)
	default:
		_, _, ok := detectedFileType(name, data)
		return ok
	}
}

func prepareAttachments(route Route, media []SendMedia) ([]SendMedia, []outboundDocument, error) {
	var images []SendMedia
	var files []outboundDocument
	total := 0
	for _, item := range media {
		switch item.Kind {
		case "", "image":
			images = append(images, item)
		case "file":
			if !nativeConversation(route) {
				return nil, nil, bridgeError("CHANNEL_MESSAGE_TYPE_UNSUPPORTED", "files require an Agenrena conversation", false)
			}
			if item.URL != "" {
				return nil, nil, invalidDocument("file attachments require a local path")
			}
			name := item.Name
			if name == "" {
				name = filepath.Base(item.Path)
			}
			data, err := ReadDocument(item.Path, name)
			if err != nil {
				return nil, nil, err
			}
			total += len(data)
			if total > defaultMaxTotalMediaBytes {
				return nil, nil, invalidDocument("documents exceed the 50 MiB total limit")
			}
			files = append(files, outboundDocument{name: name, data: data})
		default:
			return nil, nil, invalidDocument("media kind must be image or file")
		}
	}
	return images, files, nil
}

func (client *APIClient) uploadDocument(ctx context.Context, file outboundDocument) (string, error) {
	result, err := client.doJSONWithRetry(ctx, http.MethodPost, "/channels/messages/files/presign/", map[string]any{
		"kind": "file", "name": file.name, "size_bytes": len(file.data),
	}, true)
	if err != nil {
		return "", apiRPCError(err, true)
	}
	id, _ := result["id"].(string)
	target, _ := result["upload_url"].(string)
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(file.data))
	if id == "" || err != nil || request.URL.Scheme != "https" || request.URL.Hostname() == "" || request.URL.User != nil {
		return "", bridgeError("API_ERROR", "invalid file upload target", false)
	}
	// These three values are signed by the server. Never copy the API bearer
	// credential to storage or follow a redirect containing the document.
	headers, _ := result["headers"].(map[string]any)
	for _, key := range []string{"Content-Type", "Content-Disposition", "If-None-Match"} {
		value, _ := headers[key].(string)
		if value == "" || strings.ContainsAny(value, "\r\n") {
			return "", bridgeError("API_ERROR", "invalid file upload headers", false)
		}
		request.Header.Set(key, value)
	}
	if request.Header.Get("Content-Type") != "application/octet-stream" || request.Header.Get("If-None-Match") != "*" {
		return "", bridgeError("API_ERROR", "unexpected file upload headers", false)
	}
	uploader := *client.httpClient()
	uploader.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := uploader.Do(request)
	if err != nil {
		return "", bridgeError("NETWORK_ERROR", "file upload failed", true)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", bridgeError("API_ERROR", "file upload failed: "+http.StatusText(response.StatusCode), response.StatusCode == 429 || response.StatusCode >= 500)
	}
	return id, nil
}
