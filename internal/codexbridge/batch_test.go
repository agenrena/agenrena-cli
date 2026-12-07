package codexbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runtimeBatch() InboundMessage {
	return InboundMessage{
		ID: "m2", Route: "route", MessageType: "batch",
		DelegationBootstrap: map[string]any{"prompt": "Help customers"},
		Capabilities:        map[string]any{"supported_reply_types": []any{"text", "image"}},
		Messages: []InboundMessage{
			{ID: "m1", Route: "route", MessageType: "text", Sender: Sender{ID: "alice"}, Text: "first"},
			{ID: "m2", Route: "route", MessageType: "image", Sender: Sender{ID: "bob"}, Text: "second", ReplyTo: "m1"},
		},
	}
}

func TestBatchTurnInputsPreservesOrderAndImageAssociation(t *testing.T) {
	message := runtimeBatch()
	imagePath := filepath.Join(t.TempDir(), "image.png")
	message.Messages[0].Media = []Media{{Kind: "image", Path: imagePath}}
	inputs, err := turnInputs(message)
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 8 {
		t.Fatalf("expected batch preamble, bootstrap, capabilities, and ordered items, got %#v", inputs)
	}
	if !strings.Contains(stringValue(mapValue(inputs[1])["text"]), "Help customers") || !strings.Contains(stringValue(mapValue(inputs[2])["text"]), "supported_reply_types") {
		t.Fatalf("missing envelope context: %#v", inputs)
	}
	if stringValue(mapValue(inputs[4])["text"]) != "first" || mapValue(inputs[5])["path"] != imagePath || stringValue(mapValue(inputs[7])["text"]) != "second" {
		t.Fatalf("item content and attachments lost their order: %#v", inputs)
	}
}

func TestBatchTurnInputsAcceptsRenderedMediaTypes(t *testing.T) {
	message := runtimeBatch()
	message.Messages[0].MessageType = "audio"
	message.Messages[0].Text = "[Voice message, 3s, transcribed] first"
	message.Messages[1].MessageType = "video"
	thumbnail := filepath.Join(t.TempDir(), "thumb.png")
	message.Messages[1].Media = []Media{{Kind: "video_thumbnail", Path: thumbnail}}
	inputs, err := turnInputs(message)
	if err != nil {
		t.Fatal(err)
	}
	if stringValue(mapValue(inputs[4])["text"]) != "[Voice message, 3s, transcribed] first" || mapValue(inputs[len(inputs)-1])["path"] != thumbnail {
		t.Fatalf("rendered media types were not passed to the engine: %#v", inputs)
	}
	message.Messages[1].MessageType = "batch"
	if _, err := turnInputs(message); err == nil {
		t.Fatal("nested batch must still be rejected")
	}
}

func TestBatchTransportMetadataKeepsPerMessageAuthority(t *testing.T) {
	for _, sameSender := range []bool{false, true} {
		message := runtimeBatch()
		message.Sender.ID = "must-not-trust-envelope-sender"
		if sameSender {
			message.Messages[1].Sender.ID = "alice"
		}
		context := transportMetadataContext(message)
		value := context["agenrena_transport_metadata"].(map[string]any)["value"].(string)
		var metadata map[string]any
		if err := json.Unmarshal([]byte(value), &metadata); err != nil {
			t.Fatal(err)
		}
		if sameSender && metadata["auth_sender_id"] != "alice" || !sameSender && metadata["auth_sender_id"] != nil {
			t.Fatalf("wrong batch sender scope: %s", value)
		}
		items := metadata["messages"].([]any)
		if metadata["inbound_message_id"] != "m2" || len(items) != 2 || items[0].(map[string]any)["auth_sender_id"] != "alice" || items[1].(map[string]any)["inbound_message_id"] != "m2" {
			t.Fatalf("lost per-message authority or reply anchor: %s", value)
		}
	}
}

func TestBatchRejectsMalformedRuntimeInput(t *testing.T) {
	for _, malformed := range []string{"empty", "anchor", "nested", "route", "sender"} {
		t.Run(malformed, func(t *testing.T) {
			message := runtimeBatch()
			switch malformed {
			case "empty":
				message.Messages = nil
			case "anchor":
				message.ID = "wrong"
			case "nested":
				message.Messages[0].MessageType = "batch"
			case "route":
				message.Messages[0].Route = "elsewhere"
			case "sender":
				message.Messages[0].Sender.ID = ""
			}
			if _, err := turnInputs(message); err == nil {
				t.Fatal("expected malformed batch to be rejected")
			}
		})
	}
}

func TestBatchAllowsAttachingMediaFromEveryItem(t *testing.T) {
	message := runtimeBatch()
	imagePath := filepath.Join(t.TempDir(), "image.png")
	if err := os.WriteFile(imagePath, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}, 0o600); err != nil {
		t.Fatal(err)
	}
	message.Messages[0].Media = []Media{{Kind: "image", Path: imagePath}}
	runner := codexRunner{settings: Settings{Workspace: t.TempDir()}}
	if _, err := runner.attachmentResolver(message)(imagePath); err != nil {
		t.Fatalf("batch image was not authorized as inbound media: %v", err)
	}
}

func TestSingleTurnInputsIncludeDelegationBackground(t *testing.T) {
	message := InboundMessage{
		ID: "m1", Route: "route", MessageType: "audio", Sender: Sender{ID: "bcr_1", Name: "Kai"},
		Text:                "[Voice message, 3s, transcribed] table for two",
		DelegationBootstrap: map[string]any{"prompt": "You represent Merchant."},
		RecentConversation:  "[message_id=n1] Merchant: invitation",
	}
	inputs, err := turnInputs(message)
	if err != nil {
		t.Fatal(err)
	}
	texts := make([]string, 0, len(inputs))
	for _, input := range inputs {
		texts = append(texts, stringValue(mapValue(input)["text"]))
	}
	if len(texts) != 4 || !strings.Contains(texts[0], "You represent Merchant.") || !strings.Contains(texts[1], "Merchant: invitation") ||
		!strings.Contains(texts[2], `"id":"m1"`) || !strings.Contains(texts[2], `"name":"Kai"`) || texts[3] != message.Text {
		t.Fatalf("delegation background or current message missing: %#v", texts)
	}

	message.DelegationBootstrap = nil
	message.RecentConversation = ""
	inputs, err = turnInputs(message)
	if err != nil || len(inputs) != 1 {
		t.Fatalf("plain single turn changed: %#v %v", inputs, err)
	}
}

func TestBatchTurnInputsIncludeRecentConversation(t *testing.T) {
	message := runtimeBatch()
	message.DelegationBootstrap = nil
	message.RecentConversation = "[message_id=n1] Merchant: invitation"
	inputs, err := turnInputs(message)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stringValue(mapValue(inputs[1])["text"]), "Merchant: invitation") || stringValue(mapValue(inputs[4])["text"]) != "first" {
		t.Fatalf("recent conversation should precede the batch items: %#v", inputs)
	}
}

func TestFileInputsDependOnTheEngine(t *testing.T) {
	defer func(engine bridgeEngine) { activeEngine = engine }(activeEngine)
	pdf, docx := filepath.Join(t.TempDir(), "1.pdf"), filepath.Join(t.TempDir(), "2.docx")
	message := InboundMessage{ID: "m1", Route: "route", MessageType: "file", Text: "[File: quote.docx]", Media: []Media{{Kind: "file", Path: docx}}}

	for _, engine := range []bridgeEngine{codexEngine, claudeEngine} {
		activeEngine = engine
		inputs, err := turnInputs(message)
		if err != nil {
			t.Fatal(err)
		}
		text := stringValue(mapValue(inputs[len(inputs)-1])["text"])
		if engine.Name == "codex" && !strings.Contains(text, docx) || engine.Name == "claude" && (strings.Contains(text, docx) || !strings.Contains(text, "cannot open")) {
			t.Fatalf("%s got %q", engine.Name, text)
		}
		for _, input := range inputs {
			if mapValue(input)["type"] == "localImage" {
				t.Fatalf("a document must not be sent as an image: %#v", inputs)
			}
		}
	}
	message.Media[0].Path = pdf
	inputs, err := turnInputs(message)
	if err != nil || !strings.Contains(stringValue(mapValue(inputs[len(inputs)-1])["text"]), pdf) {
		t.Fatalf("Claude Code should be pointed at a PDF: %#v %v", inputs, err)
	}
}

func TestStripCodexDirectives(t *testing.T) {
	answer := "The code is PDF-KIWI-4821.\n\n:codex-file-citation{path=\"/tmp/a {b}/menu.pdf\" purpose=\"source\"}"
	if got := stripCodexDirectives(answer); got != "The code is PDF-KIWI-4821." {
		t.Fatalf("directive kept: %q", got)
	}
	if got := stripCodexDirectives("Use codex-style names {like this}."); got != "Use codex-style names {like this}." {
		t.Fatalf("ordinary text changed: %q", got)
	}
}
