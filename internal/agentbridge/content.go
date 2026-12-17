package agentbridge

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const ContentPath = "/content/get/"

var contentPathPattern = regexp.MustCompile(`^/s/[peic]/[A-Za-z0-9_-]{1,100}/?$`)
var contentUUIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func ContentKinds() []string {
	return []string{"post", "public_event", "public_identity", "communication_profile"}
}

// ShareSnapshot selects display text only. The stored share also contains
// identifiers and media references that must stay out of model inputs.
func ShareSnapshot(share map[string]any) map[string]string {
	item := make(map[string]string)
	add := func(key string, raw any) {
		if value, ok := raw.(string); ok && strings.TrimSpace(value) != "" {
			item[key] = strings.TrimSpace(value)
		}
	}
	for _, key := range []string{"kind", "title", "url"} {
		add(key, share[key])
	}
	switch item["kind"] {
	case "post":
		// The snapshot title is the author's display name.
		add("description", share["description"])
	case "public_event":
		business, _ := share["business"].(map[string]any)
		add("business_name", business["name"])
		for _, key := range []string{"starts_at", "ends_at", "timezone", "location_text"} {
			add(key, share[key])
		}
	case "public_identity":
		for _, key := range []string{"description", "handle", "identity_type"} {
			add(key, share[key])
		}
	}
	return item
}

// The URL is a reference in the POST body. Only the server knows the allowed share origin.
func ValidateContentQuery(args map[string]any) error {
	if raw, ok := args["url"].(string); ok && len(args) == 1 {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 1000 || (u.Scheme != "https" && u.Scheme != "http") ||
			u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !contentPathPattern.MatchString(u.EscapedPath()) {
			return errors.New("expected an Agenrena share URL for a post, public event, public identity or communication card")
		}
		return nil
	}
	kind, _ := args["type"].(string)
	id, _ := args["id"].(string)
	if len(args) != 2 || !slices.Contains(ContentKinds(), kind) || !contentUUIDPattern.MatchString(id) {
		return errors.New("provide url alone or a supported type and UUID id together")
	}
	return nil
}

// ValidateContentResult checks the shared CLI and bridge response envelope.
func ValidateContentResult(result map[string]any) error {
	kind, _ := result["kind"].(string)
	if _, ok := result["content"].(map[string]any); !ok || !slices.Contains(ContentKinds(), kind) {
		return errors.New("invalid content response")
	}
	return nil
}

func (service *Service) GetContent(ctx context.Context, args map[string]any) (map[string]any, error) {
	service.mu.Lock()
	api := service.api
	ready := service.initialized && !service.closed
	service.mu.Unlock()
	if !ready || api == nil {
		return nil, bridgeError("NOT_INITIALIZED", "bridge is not initialized", false)
	}
	if err := ValidateContentQuery(args); err != nil {
		return nil, bridgeError("INVALID_PARAMS", err.Error(), false)
	}
	result, err := api.doJSONOnce(ctx, http.MethodPost, ContentPath, args)
	if err != nil {
		if cause, ok := err.(*APIError); ok {
			switch cause.Code {
			case "API_RESPONSE_INVALID":
				return nil, bridgeError(cause.Code, "invalid content response", false)
			case "AGENT_PERMISSION_DENIED":
				return nil, bridgeError(cause.Code, "Content lookup requires content.read.", false)
			case "CONTENT_NOT_FOUND":
				return nil, bridgeError(cause.Code, "Content is unavailable to this Agent.", false)
			case "VALIDATION_ERROR":
				return nil, bridgeError("INVALID_PARAMS", "Invalid Agenrena content reference.", false)
			}
		}
		return nil, apiRPCError(err, true)
	}
	if err := ValidateContentResult(result); err != nil {
		return nil, bridgeError("API_RESPONSE_INVALID", err.Error(), false)
	}
	return result, nil
}
