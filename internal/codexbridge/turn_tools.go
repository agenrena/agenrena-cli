package codexbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

func chatToolDefinitions(effects bool) []map[string]any {
	tools := []map[string]any{handoffTool(), attachImageTool(), inputRequestTool(), showcaseTool(), publicEventsTool(), attachFileTool(), locationTool(), contentTool()}
	if effects {
		tools = append(tools, playEffectTool(), stopEffectTool())
	}
	return tools
}

// turnTools applies the Agenrena tool contract for one model turn. Runners
// translate their engine's tool calls into call and return its text result.
type turnTools struct {
	handoff func(context.Context, string) error
	attach  func(string) (Media, error)
	options turnToolOptions

	attachments       []Media
	documentBytes     int
	attachmentKeys    map[string]bool
	handedOff         bool
	handoffCalled     bool
	handoffErr        error
	lastToolMessageID string
	sentMessages      map[string]bool
	effectCalls       map[string]effectCall
}

func newTurnTools(handoff func(context.Context, string) error, attach func(string) (Media, error), options ...turnToolOptions) *turnTools {
	tools := &turnTools{
		handoff: handoff, attach: attach,
		attachments: make([]Media, 0, maxOutboundMediaCount), attachmentKeys: make(map[string]bool),
		sentMessages: make(map[string]bool),
	}
	if len(options) > 0 {
		tools.options = options[0]
	}
	return tools
}

func (tools *turnTools) addAttachment(media Media) bool {
	key := mediaIdentity(media)
	if key == "" || tools.attachmentKeys[key] || len(tools.attachments) >= maxOutboundMediaCount {
		return false
	}
	tools.attachmentKeys[key] = true
	tools.attachments = append(tools.attachments, media)
	return true
}

// call handles one Agenrena tool. handled is false for tools outside the
// contract. A non-nil err means the turn must end after the result is returned.
func (tools *turnTools) call(ctx context.Context, name, callID string, args map[string]any) (text string, success, handled bool, err error) {
	switch name {
	case playEffectToolName, stopEffectToolName:
		if tools.options.executeEffect == nil || tools.handedOff {
			return name + " is unavailable for this turn", false, true, nil
		}
		text, success = tools.callEffect(ctx, name, callID, args)
		return text, success, true, nil
	case publicEventsToolName, contentToolName:
		lookup := tools.options.listPublicEvents
		if name == contentToolName {
			lookup = tools.options.getContent
		}
		if lookup == nil || tools.handedOff {
			return name + " is unavailable for this turn", false, true, nil
		}
		page, lookupErr := lookup(ctx, args)
		if lookupErr != nil {
			return lookupErr.Error(), false, true, nil
		}
		raw, marshalErr := json.Marshal(page)
		if marshalErr != nil {
			return "Could not read " + name + " result", false, true, nil
		}
		return string(raw), true, true, nil
	case inputRequestToolName, showcaseToolName, locationToolName:
		sender := tools.options.sendInputRequest
		if name == showcaseToolName {
			sender = tools.options.sendShowcase
		} else if name == locationToolName {
			sender = tools.options.sendLocation
		}
		var sendErr error
		var sent agentbridge.SendResult
		if sender == nil || tools.handedOff {
			sendErr = errors.New(name + " is unavailable for this turn")
		} else {
			sent, sendErr = sender(ctx, callID, args)
		}
		text = "The form was sent to the customer. Finish this turn; the submission will arrive as a new message."
		if name == showcaseToolName {
			text = "The showcase and introduction were sent. Finish without repeating the introduction."
		} else if name == locationToolName {
			text = "The map pin was sent."
		}
		if sendErr != nil {
			text = sendErr.Error()
			var rpc *agentbridge.RPCError
			if errors.As(sendErr, &rpc) && rpc.Fields != nil {
				if details, err := json.Marshal(rpc.Fields); err == nil {
					text += " Fields: " + string(details)
				}
			}
		} else {
			// Replaying an earlier tool call does not publish a new message.
			if !tools.sentMessages[sent.MessageID] {
				tools.lastToolMessageID = sent.MessageID
				tools.sentMessages[sent.MessageID] = true
			}
			text += " Request message ID: " + sent.MessageID
		}
		if replyAuthorityLost(sendErr) {
			err = sendErr
		}
		return text, sendErr == nil, true, err
	case handoffToolName:
		if !tools.handoffCalled {
			tools.handoffCalled = true
			tools.handoffErr = tools.handoff(ctx, stringValue(args["reason"]))
			tools.handedOff = tools.handoffErr == nil
		}
		if tools.handoffErr != nil {
			return tools.handoffErr.Error(), false, true, nil
		}
		return "The conversation was handed off to its human responder.", true, true, nil
	case attachFileToolName:
		if tools.options.attachFile == nil || tools.handedOff {
			return "attach_file is unavailable for this turn", false, true, nil
		}
		path, ok := args["path"].(string)
		if !ok || len(args) != 1 {
			return "attach_file accepts only a path", false, true, nil
		}
		media, attachErr := tools.options.attachFile(path)
		if attachErr != nil {
			return attachErr.Error(), false, true, nil
		}
		if tools.documentBytes+len(media.document) > maxTotalOutboundMedia {
			return "Documents exceed the 50 MiB reply limit.", false, true, nil
		}
		if !tools.addAttachment(media) {
			return "Duplicate document or too many attachments.", false, true, nil
		}
		tools.documentBytes += len(media.document)
		return "The document is queued for the final reply.", true, true, nil
	case attachImageToolName:
		media, attachErr := tools.attach(stringValue(args["path"]))
		if attachErr != nil {
			return attachErr.Error(), false, true, nil
		}
		if !tools.addAttachment(media) {
			return fmt.Sprintf("The image was not attached. A reply carries at most %d attachments, and that image may already be attached.", maxOutboundMediaCount), false, true, nil
		}
		return "The image was attached to the reply.", true, true, nil
	default:
		return "", false, false, nil
	}
}
