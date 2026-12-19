package agentbridge

import (
	"context"
	"net/http"
	"net/url"
)

type EffectParams struct {
	Route     string         `json:"route"`
	Action    string         `json:"action"`
	Arguments map[string]any `json:"arguments"`
}

func SupportsEffects(route string, capabilities map[string]any) bool {
	if capabilities["assistant_effects"] != true {
		return false
	}
	target, err := DecodeRoute(route)
	return err == nil && target.Source == "agenrena" && target.ConversationID != "" && !IsDiscoveryInquiryRoute(target)
}

func (service *Service) ExecuteEffect(ctx context.Context, params EffectParams) (map[string]any, error) {
	service.mu.Lock()
	api := service.api
	initialized := service.initialized && !service.closed
	allowed := service.replyTypes[params.Route].effects
	service.mu.Unlock()
	if !initialized || api == nil {
		return nil, bridgeError("NOT_INITIALIZED", "bridge is not initialized", false)
	}
	if !allowed {
		return nil, bridgeError("EFFECT_UNAVAILABLE", "effects are unavailable for this conversation", false)
	}
	route, err := DecodeRoute(params.Route)
	if err != nil {
		return nil, err
	}
	if params.Action != "play_effect" && params.Action != "stop_effect" {
		return nil, bridgeError("EFFECT_INVALID", "invalid effect action", false)
	}
	body := map[string]any{"action": params.Action}
	for key, value := range params.Arguments {
		if !(params.Action == "play_effect" && (key == "effect" || key == "duration" || key == "scheduled_at") ||
			params.Action == "stop_effect" && key == "include_scheduled") {
			return nil, bridgeError("EFFECT_INVALID", "invalid effect argument", false)
		}
		body[key] = value
	}
	// A retry after a lost response could schedule the same effect twice.
	result, err := api.doJSONOnce(ctx, http.MethodPost, "/channels/conversations/"+url.PathEscape(route.ConversationID)+"/effects/", body)
	unknown := err == nil && result["success"] != true
	if cause, ok := err.(*APIError); ok {
		unknown = cause.Ambiguous || cause.Status == http.StatusRequestTimeout ||
			cause.Status >= 500 || cause.Code == "API_RESPONSE_INVALID"
	}
	if unknown {
		return nil, bridgeError("DELIVERY_UNKNOWN", "Effect outcome is unknown. Do not retry.", false)
	}
	if err != nil {
		return nil, apiRPCError(err, false)
	}
	return result, nil
}
