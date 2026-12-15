package agentbridge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// PublicEventsPath validates CLI and model arguments identically. The API key
// selects the business. No caller can pass a host, viewer or registration ID.
func PublicEventsPath(args map[string]any) (string, error) {
	q := url.Values{}
	for key, raw := range args {
		switch key {
		case "start", "end", "query":
			value, ok := raw.(string)
			value = strings.TrimSpace(value)
			if !ok || value == "" {
				return "", fmt.Errorf("%s must be a non-empty string", key)
			}
			if key == "query" && utf8.RuneCountInString(value) > 100 {
				return "", errors.New("query cannot exceed 100 characters")
			}
			q.Set(key, value)
		case "offset":
			// JSON numbers arrive as float64. The CLI supplies a parsed integer.
			var offset int
			switch n := raw.(type) {
			case int:
				offset = n
			case float64:
				if n != math.Trunc(n) || n < 0 || n > math.MaxInt32 {
					return "", errors.New("invalid offset")
				}
				offset = int(n)
			default:
				return "", errors.New("offset must be an integer")
			}
			if offset < 0 || offset > math.MaxInt32 {
				return "", errors.New("invalid offset")
			}
			q.Set(key, strconv.Itoa(offset))
		default:
			return "", fmt.Errorf("unknown public events option %q", key)
		}
	}
	if q.Has("start") || q.Has("end") {
		start, sErr := time.Parse(time.RFC3339, q.Get("start"))
		end, eErr := time.Parse(time.RFC3339, q.Get("end"))
		if sErr != nil || eErr != nil {
			return "", errors.New("provide both start and end as RFC3339 timestamps with time zones")
		}
		if !end.After(start) || end.Sub(start) > 92*24*time.Hour {
			return "", errors.New("end must be after start and within 92 days")
		}
	}
	path := "/public-events/"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return path, nil
}

func (service *Service) ListPublicEvents(ctx context.Context, args map[string]any) (map[string]any, error) {
	service.mu.Lock()
	api := service.api
	ready := service.initialized && !service.closed
	service.mu.Unlock()
	if !ready || api == nil {
		return nil, bridgeError("NOT_INITIALIZED", "bridge is not initialized", false)
	}
	path, err := PublicEventsPath(args)
	if err != nil {
		return nil, bridgeError("INVALID_PARAMS", err.Error(), false)
	}
	result, err := api.doJSONOnce(ctx, http.MethodGet, path, nil)
	if err != nil {
		if cause, ok := err.(*APIError); ok && (cause.Code == "AGENT_PERMISSION_DENIED" || cause.Code == "AGENT_BUSINESS_REQUIRED") {
			return nil, bridgeError(cause.Code, "Public event listings require a business Agent with public_events.read.", false)
		}
		return nil, apiRPCError(err, true)
	}
	if _, ok := result["events"].([]any); !ok {
		return nil, bridgeError("API_RESPONSE_INVALID", "Missing public event list", false)
	}
	return result, nil
}
