package codexbridge

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

const (
	attachFileToolName       = "attach_file"
	locationToolName         = "send_location"
	fileLocationInstructions = "Use attach_file only for documents the recipient is authorized to receive. It queues a snapshot for the final reply. Never attach secrets, configuration or unrelated workspace files. Use send_location for a requested fixed map pin only with coordinates supplied by the user or verified by a reliable lookup. Never guess coordinates from an address. Each pin is sent immediately. If a channel does not advertise file or location, use text instead."
)

func attachFileTool() map[string]any {
	return map[string]any{
		"type": "function", "name": attachFileToolName,
		"description": "Queue one PDF, DOCX, XLSX, PPTX, CSV, TXT, MD or JSON document (up to 10 MB) for the final reply. Repeat for more files. Requires file in supported_reply_types.",
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"path"},
			"properties": map[string]any{"path": map[string]any{"type": "string", "description": "Absolute path in this workspace or a document received in this turn."}}},
	}
}

func locationTool() map[string]any {
	return map[string]any{
		"type": "function", "name": locationToolName,
		"description": "Send one fixed map pin immediately to this conversation. Requires location in supported_reply_types. Use verified coordinates only. Omit unknown optional fields.",
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"latitude", "longitude"},
			"properties": map[string]any{
				"latitude":        map[string]any{"type": "number", "minimum": -90, "maximum": 90},
				"longitude":       map[string]any{"type": "number", "minimum": -180, "maximum": 180},
				"label":           map[string]any{"type": "string", "maxLength": 200},
				"address":         map[string]any{"type": "string", "maxLength": 500},
				"google_place_id": map[string]any{"type": "string", "minLength": 1},
			}},
	}
}

func requireReplyType(message InboundMessage, kind string) error {
	route, err := agentbridge.DecodeRoute(message.Route)
	if err != nil || route.ConversationID == "" || (route.Source != "agenrena" && route.Source != "") || agentbridge.IsDiscoveryInquiryRoute(route) {
		return fmt.Errorf("%s requires an Agenrena conversation", kind)
	}
	if !agentbridge.SupportsReply(message.Capabilities, kind) {
		return fmt.Errorf("this conversation does not advertise %s; use text instead", kind)
	}
	return nil
}

func locationParams(message InboundMessage, callID string, args map[string]any) (agentbridge.SendParams, error) {
	if strings.TrimSpace(callID) == "" {
		return agentbridge.SendParams{}, errors.New("send_location requires a tool call id")
	}
	if err := requireReplyType(message, "location"); err != nil {
		return agentbridge.SendParams{}, err
	}
	if err := agentbridge.ValidateLocation(args); err != nil {
		return agentbridge.SendParams{}, err
	}
	return agentbridge.SendParams{Route: message.Route, ReplyTo: message.ID, Location: args,
		ClientMessageID: stableOperationID("location", message.ID, callID)}, nil
}

// Resolve inbound paths before the runtime starts. The tool cannot nominate a
// different workspace, inbound message or display name.
func fileResolver(workspace string, message InboundMessage) func(string) (Media, error) {
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil || !filepath.IsAbs(root) {
		root = ""
	}
	items := message.Messages
	if message.MessageType != "batch" {
		items = []InboundMessage{message}
	}
	inbound := make(map[string]string)
	for _, item := range items {
		for _, m := range item.Media {
			if m.Kind == "file" && filepath.IsAbs(m.Path) {
				if resolved, err := filepath.EvalSymlinks(m.Path); err == nil {
					inbound[resolved] = m.Name
				}
			}
		}
	}
	return func(path string) (Media, error) {
		if err := requireReplyType(message, "file"); err != nil {
			return Media{}, err
		}
		if !filepath.IsAbs(path) {
			return Media{}, errors.New("attach_file requires an absolute path")
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return Media{}, errors.New("attach_file cannot resolve the file")
		}
		name, received := inbound[resolved]
		if !received {
			if root == "" || !pathWithinRoot(root, resolved) {
				return Media{}, errors.New("attach_file requires a workspace document or a file from this message")
			}
			relative, _ := filepath.Rel(root, resolved)
			for _, part := range strings.Split(relative, string(filepath.Separator)) {
				if strings.HasPrefix(part, ".") {
					return Media{}, errors.New("attach_file cannot send hidden workspace files")
				}
			}
		}
		if name == "" {
			name = filepath.Base(resolved)
		}
		data, err := agentbridge.ReadDocument(resolved, name)
		if err != nil {
			return Media{}, err
		}
		return Media{Kind: "file", Path: resolved, Name: name, document: data}, nil
	}
}

func withFileResolver(options []turnToolOptions, workspace string, message InboundMessage) turnToolOptions {
	var opts turnToolOptions
	if len(options) > 0 {
		opts = options[0]
	}
	opts.attachFile = fileResolver(workspace, message)
	return opts
}
