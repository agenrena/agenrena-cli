package agentbridge

import (
	"context"
	"math"
	"strings"
	"unicode/utf8"
)

func nativeConversation(route Route) bool {
	return (route.Source == "" || route.Source == "agenrena") && route.ConversationID != "" && !IsDiscoveryInquiryRoute(route)
}

// ValidateLocation accepts fixed pins only. A caller cannot supply a map URL
// or change the destination through the location payload.
func ValidateLocation(pin map[string]any) error {
	invalid := func(field string) error {
		return bridgeError("CHAT_LOCATION_INVALID", "invalid or missing location field: "+field, false)
	}
	for key, limit := range map[string]float64{"latitude": 90, "longitude": 180} {
		n, ok := pin[key].(float64)
		if !ok || math.IsNaN(n) || math.Abs(n) > limit {
			return invalid(key)
		}
	}
	for key, raw := range pin {
		switch key {
		case "latitude", "longitude":
			continue
		case "label", "address", "google_place_id":
			s, ok := raw.(string)
			if !ok || (key == "label" && utf8.RuneCountInString(s) > 200) ||
				(key == "address" && utf8.RuneCountInString(s) > 500) ||
				(key == "google_place_id" && strings.TrimSpace(s) == "") {
				return invalid(key)
			}
		default:
			return invalid(key)
		}
	}
	return nil
}

func (client *APIClient) sendLocation(ctx context.Context, route Route, params SendParams) (SendResult, error) {
	if !nativeConversation(route) {
		return SendResult{}, bridgeError("CHANNEL_MESSAGE_TYPE_UNSUPPORTED", "locations require an Agenrena conversation", false)
	}
	if params.Text != "" || len(params.Media) > 0 || params.Showcase != nil || params.InputRequest != nil || (params.Format != "" && params.Format != "plain") {
		return SendResult{}, bridgeError("CHAT_LOCATION_INVALID", "a location must be sent on its own", false)
	}
	if err := ValidateLocation(params.Location); err != nil {
		return SendResult{}, err
	}
	if params.ClientMessageID == "" {
		id, err := NewOperationID()
		if err != nil {
			return SendResult{}, err
		}
		params.ClientMessageID = id
	}
	if len(params.ClientMessageID) > 100 {
		return SendResult{}, bridgeError("MESSAGE_INVALID", "clientMessageId exceeds 100 characters", false)
	}
	body := outboundMessageBody(route, params.ClientMessageID, params.ReplyTo)
	body["message_type"], body["location"] = "location", params.Location
	id, err := client.sendOutboundMessage(ctx, body)
	if err != nil {
		return SendResult{}, err
	}
	if id == "" {
		return SendResult{}, bridgeError("DELIVERY_UNKNOWN", "location send returned no message id", false)
	}
	return SendResult{MessageID: id, ClientMessageID: params.ClientMessageID}, nil
}
