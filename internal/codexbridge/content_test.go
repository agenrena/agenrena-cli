package codexbridge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestContentToolAndShareInputs(t *testing.T) {
	const link = "https://example.org/s/c/card/"
	const profileLink = "https://example.org/s/i/public/"
	calls := 0
	tools := newTurnTools(nil, nil, turnToolOptions{getContent: func(_ context.Context, args map[string]any) (map[string]any, error) {
		calls++
		if urls, ok := args["urls"].([]any); !ok || len(urls) != 1 || urls[0] != profileLink {
			t.Fatal(args)
		}
		return map[string]any{"kind": "public_identity", "results": []any{map[string]any{"content": map[string]any{"display_name": "Public profile"}}}}, nil
	}})
	share := map[string]any{"title": "Alice", "kind": "communication_profile", "url": link, "id": "private-id", "short_id": "internal-only"}
	batch := runtimeBatch()
	batch.Messages[0].MessageType = "share"
	batch.Messages[0].Text = "[Shared communication_profile: Alice]\n" + link
	batch.Messages[0].Metadata = map[string]any{"share": share}
	batch.Messages[1].ReplyToPreview = map[string]any{"share": share}
	for _, msg := range []InboundMessage{batch.Messages[0], batch.Messages[1], batch} {
		inputs, err := turnInputs(msg)
		data, _ := json.Marshal(inputs)
		if err != nil || !strings.Contains(string(data), link) || strings.Contains(string(data), "private-id") || strings.Contains(string(data), "internal-only") {
			t.Fatalf("inputs=%s err=%v", data, err)
		}
	}
	if batch.Messages[0].Metadata["share"] == nil || calls != 0 {
		t.Fatal("unexpected side effect")
	}
	text, ok, handled, err := tools.call(context.Background(), contentToolName, "lookup", map[string]any{"urls": []any{profileLink}})
	if err != nil || !ok || !handled || !strings.Contains(text, "Public profile") || calls != 1 || tools.lastToolMessageID != "" || len(tools.sentMessages) != 0 {
		t.Fatalf("result=%s err=%v", text, err)
	}
	tools.handedOff = true
	if _, ok, _, _ := tools.call(context.Background(), contentToolName, "again", nil); ok || calls != 1 {
		t.Fatal("lookup after handoff")
	}
}

func TestQuotedEventSnapshotInSingleAndBatchInputs(t *testing.T) {
	const link = "https://app.example/s/e/demo/"
	batch := runtimeBatch()
	preview := map[string]any{
		"message_type": "share", "text": "市集\n" + link, "id": "prior-message",
		"share": map[string]any{
			"kind": "public_event", "title": "市集", "url": link,
			"business":  map[string]any{"name": "工作室", "id": "private"},
			"starts_at": "2026-12-18T02:00:00+00:00", "ends_at": nil, "timezone": "Asia/Taipei",
			"location_text": "台北", "image": map[string]any{"key": "private"},
		},
	}
	batch.Messages[1].ReplyToPreview = preview
	for _, msg := range []InboundMessage{batch.Messages[1], batch} {
		inputs, err := turnInputs(msg)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(inputs)
		for _, field := range []string{"市集", link, "工作室", "2026-12-18T02:00:00+00:00", "Asia/Taipei", "台北"} {
			if strings.Count(string(raw), field) != 1 {
				t.Errorf("expected %q once in %s", field, raw)
			}
		}
		if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "ends_at") {
			t.Errorf("unexpected quote fields: %s", raw)
		}
	}
	if preview["text"] == nil || preview["share"] == nil {
		t.Fatal("mutated original preview")
	}
	preview["retracted_at"] = "2026-12-17T12:00:00Z"
	inputs, err := turnInputs(batch)
	raw, _ := json.Marshal(inputs)
	if err != nil || strings.Contains(string(raw), link) || strings.Contains(string(raw), "市集") {
		t.Fatalf("retracted quote: %s, err=%v", raw, err)
	}
}
