package codexbridge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

func TestFileToolSnapshotsDocumentsBeforeReply(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	path := filepath.Join(workspace, "報價.csv")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	inbound := filepath.Join(t.TempDir(), "1.pdf")
	if err := os.WriteFile(inbound, []byte("%PDF-1.4"), 0600); err != nil {
		t.Fatal(err)
	}
	message := publicFormMessage(t)
	message.MessageType = "batch"
	message.Messages = []InboundMessage{{Media: []Media{{Kind: "file", Path: inbound, Name: "input.pdf"}}}}
	message.Capabilities["supported_reply_types"] = []any{"file", "location"}
	store := NewStateStore(filepath.Join(t.TempDir(), "state.json"))
	calls := 0
	service := &bridgeService{store: store, bridge: deliveryTestBridge(t, func(params agentbridge.SendParams) (agentbridge.SendResult, error) {
		calls++
		if params.Route != message.Route || params.ReplyTo != message.ID {
			t.Fatal("wrong destination")
		}
		switch calls {
		case 1:
			if params.Location["label"] != "A" || params.ClientMessageID != stableOperationID("location", message.ID, "pin") {
				t.Fatalf("pin %+v", params)
			}
			return agentbridge.SendResult{MessageID: "pin-id"}, nil
		case 2:
			if len(params.Media) != 2 || params.Media[0].Name != "報價.csv" || params.Media[1].Name != "input.pdf" || params.Media[1].Kind != "file" {
				t.Fatalf("media %+v", params.Media)
			}
			data, err := os.ReadFile(params.Media[0].Path)
			if err != nil || string(data) != "original" {
				t.Fatal("staged content changed")
			}
			return agentbridge.SendResult{MessageID: "file-id"}, nil
		default:
			t.Fatal("duplicate delivery")
			return agentbridge.SendResult{}, nil
		}
	})}
	tools := newTurnTools(nil, nil, withFileResolver([]turnToolOptions{service.turnTools(message)}, workspace, message))
	for i, p := range []string{path, inbound, path} {
		text, ok, handled, err := tools.call(ctx, attachFileToolName, "file", map[string]any{"path": p})
		if !handled || err != nil || ok != (i < 2) || calls != 0 {
			t.Fatalf("file %d: %s, %v", i, text, err)
		}
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		text, ok, handled, err := tools.call(ctx, locationToolName, "pin", map[string]any{"latitude": 25.0, "longitude": 121.5, "label": "A"})
		if !ok || !handled || err != nil || calls != 1 || tools.lastToolMessageID != "pin-id" {
			t.Fatalf("location: %s, %v", text, err)
		}
	}
	reply, err := store.Record(Reply{Route: message.Route, InboundMessageID: message.ID, Media: tools.attachments, ClientMessageID: "reply"})
	if err != nil {
		t.Fatal(err)
	}
	service.store = NewStateStore(store.path)
	if err := service.store.Load(); err != nil {
		t.Fatal(err)
	}
	if err := service.handle(ctx, message); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !service.store.Completed(message.ID) {
		t.Fatal("missing final reply")
	}
	for _, item := range reply.Media {
		if _, err := os.Stat(item.Path); !os.IsNotExist(err) {
			t.Fatal("staged file not cleaned up")
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "changed" {
		t.Fatal("workspace file altered")
	}
}

func TestFileAndLocationToolsRejectUnsafeInputs(t *testing.T) {
	message := publicFormMessage(t)
	workspace := t.TempDir()
	doc := filepath.Join(workspace, "ok.txt")
	outside := filepath.Join(t.TempDir(), "other.txt")
	hidden := filepath.Join(workspace, ".secret.txt")
	for _, path := range []string{doc, outside, hidden} {
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pin := map[string]any{"latitude": 0.0, "longitude": 0.0}
	for _, types := range []any{nil, []any{"text", "image"}} {
		message.Capabilities["supported_reply_types"] = types
		if _, err := fileResolver(workspace, message)(doc); err == nil {
			t.Fatal("file without capability")
		}
		if _, err := locationParams(message, "call", pin); err == nil {
			t.Fatal("pin without capability")
		}
	}
	message.Capabilities["supported_reply_types"] = []any{"file", "location"}
	resolve := fileResolver(workspace, message)
	for _, path := range []string{"ok.txt", outside, hidden, workspace} {
		if _, err := resolve(path); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	link := filepath.Join(workspace, "link.txt")
	if err := os.Symlink(outside, link); err == nil {
		if _, err := resolve(link); err == nil {
			t.Fatal("symlink escaped workspace")
		}
	}
	if _, err := locationParams(message, "call", map[string]any{"latitude": 1.0, "longitude": 2.0, "route": "other"}); err == nil {
		t.Fatal("allowed route override")
	}
	for _, route := range []agentbridge.Route{{Source: "line", ChatID: "chat", ConversationID: "chat"}, {Source: "agenrena", ChatID: "discovery_inquiry:123"}} {
		message.Route, _ = agentbridge.EncodeRoute(route)
		if _, err := fileResolver(workspace, message)(doc); err == nil {
			t.Fatal("unsupported channel file")
		}
		if _, err := locationParams(message, "call", pin); err == nil {
			t.Fatal("unsupported channel pin")
		}
	}
}
