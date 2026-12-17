package agentbridge

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type RPCError struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Recoverable  bool   `json:"recoverable"`
	RetryAfterMS int64  `json:"retryAfterMs,omitempty"`
	Fields       any    `json:"fields,omitempty"`
	Params       any    `json:"params,omitempty"`
	Cause        error  `json:"-"`
}

func (err *RPCError) Error() string {
	if err.Cause != nil {
		return fmt.Sprintf("%s: %v", err.Message, err.Cause)
	}
	return err.Message
}

func bridgeError(code, message string, recoverable bool) *RPCError {
	return &RPCError{Code: code, Message: message, Recoverable: recoverable}
}

func wrapBridgeError(code, message string, recoverable bool, cause error) *RPCError {
	return &RPCError{Code: code, Message: message, Recoverable: recoverable, Cause: cause}
}

const cliVersionUnsupported = "CLI_VERSION_UNSUPPORTED"

func isVersionUnsupported(apiErr *APIError) bool {
	return apiErr.Status == 426 || apiErr.Code == cliVersionUnsupported
}

// versionUnsupportedError tells the host (Connect or a terminal) that only an
// update helps, so it can offer one instead of asking for a new API key.
func versionUnsupportedError(apiErr *APIError) *RPCError {
	message := "Agenrena requires a newer CLI; update the Agenrena CLI"
	if params, ok := apiErr.Params.(map[string]any); ok {
		if minimum, ok := params["min_cli_version"].(string); ok && minimum != "" {
			message = fmt.Sprintf("Agenrena requires CLI %s or newer; update the Agenrena CLI", minimum)
		}
	}
	return &RPCError{
		Code: cliVersionUnsupported, Message: message, Recoverable: false,
		Params: apiErr.Params, Cause: apiErr,
	}
}

// upgradeVerdict says what a failed WebSocket upgrade means. A non-nil Fatal
// stops reconnecting; otherwise the caller retries after at least RetryAfter.
type upgradeVerdict struct {
	Fatal      *RPCError
	Throttled  bool
	RetryAfter time.Duration
}

// classifyUpgradeFailure turns a failed WebSocket upgrade into a verdict.
//
// Older servers reject every pre-accept failure (bad key, old CLI, connect
// rate limit) with a bare HTTP 403, so a 403 is resolved by asking the REST
// API, which still reports the real reason.
func classifyUpgradeFailure(ctx context.Context, err error, probe func(context.Context) error) upgradeVerdict {
	apiErr, ok := err.(*APIError)
	if !ok {
		text := strings.ToLower(err.Error())
		if strings.Contains(text, "http 401") || strings.Contains(text, "http 403") {
			return upgradeVerdict{Fatal: authRejected(err)}
		}
		return upgradeVerdict{}
	}
	switch {
	case isVersionUnsupported(apiErr):
		return upgradeVerdict{Fatal: versionUnsupportedError(apiErr)}
	case apiErr.Status == 401:
		return upgradeVerdict{Fatal: authRejected(apiErr)}
	case apiErr.Status == 403:
		if probe == nil {
			return upgradeVerdict{Fatal: authRejected(apiErr)}
		}
		probeErr := probe(ctx)
		if probeErr == nil {
			// Key and CLI version are accepted, so the upgrade was throttled.
			return upgradeVerdict{Throttled: true}
		}
		if probeAPIErr, ok := probeErr.(*APIError); ok {
			if isVersionUnsupported(probeAPIErr) {
				return upgradeVerdict{Fatal: versionUnsupportedError(probeAPIErr)}
			}
			if probeAPIErr.Status == 401 || probeAPIErr.Status == 403 {
				return upgradeVerdict{Fatal: authRejected(probeAPIErr)}
			}
			if probeAPIErr.Status == 429 {
				return upgradeVerdict{Throttled: true, RetryAfter: probeAPIErr.RetryAfter}
			}
		}
		return upgradeVerdict{}
	case apiErr.Status == 429:
		return upgradeVerdict{Throttled: true, RetryAfter: apiErr.RetryAfter}
	}
	return upgradeVerdict{}
}

func authRejected(cause error) *RPCError {
	return wrapBridgeError("AUTH_INVALID", "Agenrena WebSocket authentication was rejected", false, cause)
}
