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

const ContentLimit = 5
const ContentPath = "/content/get/"

var contentPathPattern = regexp.MustCompile(`^/s/([pei])/[A-Za-z0-9_-]{1,100}/?$`)
var contentUUIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func ContentKinds() []string {
	return []string{"post", "public_event", "public_identity"}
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

// ContentBatch binds a response to the kind and number of requested items.
type ContentBatch struct {
	kind  string
	count int
}

func ValidateContentQuery(args map[string]any) (ContentBatch, error) {
	invalid := errors.New("provide urls or type and ids for 1-5 Agenrena items of one kind")
	kind, _ := args["type"].(string)
	refs, urls := args["urls"].([]any)
	if urls {
		if len(args) != 1 {
			return ContentBatch{}, invalid
		}
	} else {
		refs, _ = args["ids"].([]any)
		if len(args) != 2 || !slices.Contains(ContentKinds(), kind) {
			return ContentBatch{}, invalid
		}
	}
	if len(refs) < 1 || len(refs) > ContentLimit {
		return ContentBatch{}, invalid
	}
	unsupported := errors.New("each url must be an Agenrena share URL for a post, public event or public identity, without query or fragment")
	for _, value := range refs {
		raw, _ := value.(string)
		if !urls {
			if !contentUUIDPattern.MatchString(raw) {
				return ContentBatch{}, errors.New("each id must be a UUID")
			}
			continue
		}
		// Only the server knows the allowed share origin.
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 1000 || (u.Scheme != "https" && u.Scheme != "http") ||
			u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return ContentBatch{}, unsupported
		}
		match := contentPathPattern.FindStringSubmatch(u.EscapedPath())
		if match == nil {
			return ContentBatch{}, unsupported
		}
		current := map[string]string{"p": "post", "i": "public_identity", "e": "public_event"}[match[1]]
		if kind != "" && kind != current {
			return ContentBatch{}, errors.New("all urls must be the same kind; use a separate request for each kind")
		}
		kind = current
	}
	return ContentBatch{kind: kind, count: len(refs)}, nil
}

func (batch ContentBatch) ValidateResult(result map[string]any) error {
	invalid := errors.New("invalid content response")
	rows, ok := result["results"].([]any)
	if !ok || result["kind"] != batch.kind || len(rows) != batch.count {
		return invalid
	}
	for _, value := range rows {
		row, _ := value.(map[string]any)
		if len(row) != 1 {
			return invalid
		}
		if content, ok := row["content"].(map[string]any); ok && content != nil {
			continue
		}
		failure, _ := row["error"].(map[string]any)
		if failure["code"] != "CONTENT_NOT_FOUND" {
			return invalid
		}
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
	batch, err := ValidateContentQuery(args)
	if err != nil {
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
			case "VALIDATION_ERROR":
				return nil, bridgeError("INVALID_PARAMS", "Invalid Agenrena content reference.", false)
			}
		}
		return nil, apiRPCError(err, true)
	}
	if err := batch.ValidateResult(result); err != nil {
		return nil, bridgeError("API_RESPONSE_INVALID", err.Error(), false)
	}
	return result, nil
}
