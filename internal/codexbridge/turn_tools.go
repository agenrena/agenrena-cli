package codexbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

func chatToolDefinitions() []map[string]any {
	return []map[string]any{handoffTool(), attachImageTool(), inputRequestTool(), showcaseTool(), publicEventsTool()}
}

// turnTools applies the Agenrena tool contract for one model turn. Runners
// translate their engine's tool calls into call and return its text result.
type turnTools struct {
	handoff func(context.Context, string) error
	attach  func(string) (Media, error)
	options turnToolOptions

	images            []Media
	imageKeys         map[string]bool
	handedOff         bool
	handoffCalled     bool
	handoffErr        error
	lastToolMessageID string
	sentMessages      map[string]bool
}

func newTurnTools(handoff func(context.Context, string) error, attach func(string) (Media, error), options ...turnToolOptions) *turnTools {
	tools := &turnTools{
		handoff: handoff, attach: attach,
		images: make([]Media, 0, maxOutboundMediaCount), imageKeys: make(map[string]bool),
		sentMessages: make(map[string]bool),
	}
	if len(options) > 0 {
		tools.options = options[0]
	}
	return tools
}

func (tools *turnTools) addImage(media Media) bool {
	key := mediaIdentity(media)
	if key == "" || tools.imageKeys[key] || len(tools.images) >= maxOutboundMediaCount {
		return false
	}
	tools.imageKeys[key] = true
	tools.images = append(tools.images, media)
	return true
}

// call handles one Agenrena tool. handled is false for tools outside the
// contract. A non-nil err means the turn must end after the result is returned.
func (tools *turnTools) call(ctx context.Context, name, callID string, args map[string]any) (text string, success, handled bool, err error) {
	switch name {
	case publicEventsToolName:
		if tools.options.listPublicEvents == nil || tools.handedOff {
			return name + " is unavailable for this turn", false, true, nil
		}
		page, lookupErr := tools.options.listPublicEvents(ctx, args)
		if lookupErr != nil {
			return lookupErr.Error(), false, true, nil
		}
		raw, marshalErr := json.Marshal(page)
		if marshalErr != nil {
			return "Could not read public events", false, true, nil
		}
		return string(raw), true, true, nil
	case inputRequestToolName, showcaseToolName:
		sender := tools.options.sendInputRequest
		if name == showcaseToolName {
			sender = tools.options.sendShowcase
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
	case attachImageToolName:
		media, attachErr := tools.attach(stringValue(args["path"]))
		if attachErr != nil {
			return attachErr.Error(), false, true, nil
		}
		if !tools.addImage(media) {
			return fmt.Sprintf("The image was not attached. A reply carries at most %d images, and that image may already be attached.", maxOutboundMediaCount), false, true, nil
		}
		return "The image was attached to the reply.", true, true, nil
	default:
		return "", false, false, nil
	}
}
