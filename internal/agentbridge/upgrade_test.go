package agentbridge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func rejectingUpgradeServer(t *testing.T, status int, headers map[string]string, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for name, value := range headers {
			w.Header().Set(name, value)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/agent/events/"
}

func TestDialWebSocketReturnsRejectedUpgradeAsAPIError(t *testing.T) {
	url := rejectingUpgradeServer(t, http.StatusUpgradeRequired,
		map[string]string{"Content-Type": "application/json"},
		`{"error":{"code":"CLI_VERSION_UNSUPPORTED","params":{"min_cli_version":"0.27.0","cli_version":"0.26.0","reason":"version_too_old"}}}`,
	)

	_, err := DialWebSocket(context.Background(), url, 1024, "agenrena-agent-bridge/0.26.0")

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %T %v, want *APIError", err, err)
	}
	if apiErr.Status != 426 || apiErr.Code != "CLI_VERSION_UNSUPPORTED" {
		t.Fatalf("status=%d code=%q", apiErr.Status, apiErr.Code)
	}
	params, _ := apiErr.Params.(map[string]any)
	if params["min_cli_version"] != "0.27.0" {
		t.Fatalf("params = %#v", apiErr.Params)
	}
}

func TestDialWebSocketKeepsChunkedUpgradeParams(t *testing.T) {
	url := rejectingUpgradeServer(t, http.StatusUpgradeRequired,
		map[string]string{"Content-Type": "application/json", "Transfer-Encoding": "chunked"},
		`{"error":{"code":"CLI_VERSION_UNSUPPORTED","params":{"min_cli_version":"0.27.0"}}}`,
	)

	_, err := DialWebSocket(context.Background(), url, 1024, "agenrena-agent-bridge/0.26.0")

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 426 || apiErr.Code != cliVersionUnsupported {
		t.Fatalf("err = %#v", err)
	}
	params, _ := apiErr.Params.(map[string]any)
	if params["min_cli_version"] != "0.27.0" {
		t.Fatalf("params = %#v", apiErr.Params)
	}
}

func TestDialWebSocketKeepsRetryAfterOnThrottledUpgrade(t *testing.T) {
	url := rejectingUpgradeServer(t, http.StatusTooManyRequests,
		map[string]string{"Content-Type": "application/json", "Retry-After": "17"},
		`{"error":{"code":"THROTTLED"}}`,
	)

	_, err := DialWebSocket(context.Background(), url, 1024, "agenrena-agent-bridge/0.26.0")

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 429 || apiErr.RetryAfter != 17*time.Second {
		t.Fatalf("err = %#v", err)
	}
}

func TestClassifyUpgradeFailure(t *testing.T) {
	versionErr := &APIError{Status: 426, Code: "CLI_VERSION_UNSUPPORTED", Params: map[string]any{"min_cli_version": "0.27.0"}}
	probeReturning := func(err error) func(context.Context) error {
		return func(context.Context) error { return err }
	}
	tests := []struct {
		name          string
		err           error
		probe         func(context.Context) error
		wantFatalCode string
		wantThrottled bool
		wantRetry     time.Duration
	}{
		{name: "426 asks for an update", err: versionErr, wantFatalCode: "CLI_VERSION_UNSUPPORTED"},
		{name: "401 is an invalid key", err: &APIError{Status: 401, Code: "API_KEY_INVALID"}, wantFatalCode: "AUTH_INVALID"},
		{name: "429 retries after the server's wait", err: &APIError{Status: 429, RetryAfter: 17 * time.Second}, wantThrottled: true, wantRetry: 17 * time.Second},
		{name: "older server 403 with an old CLI", err: &APIError{Status: 403}, probe: probeReturning(versionErr), wantFatalCode: "CLI_VERSION_UNSUPPORTED"},
		{name: "older server 403 with a bad key", err: &APIError{Status: 403}, probe: probeReturning(&APIError{Status: 403, Code: "API_KEY_INVALID"}), wantFatalCode: "AUTH_INVALID"},
		{name: "older server 403 with an accepted key is throttling", err: &APIError{Status: 403}, probe: probeReturning(nil), wantThrottled: true},
		{name: "older server 403 with an unreachable API retries", err: &APIError{Status: 403}, probe: probeReturning(&APIError{Message: "network down"})},
		{name: "403 without a probe stays an auth failure", err: &APIError{Status: 403}, wantFatalCode: "AUTH_INVALID"},
		{name: "server errors retry", err: &APIError{Status: 502}},
		{name: "network errors retry", err: errors.New("connection refused")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			verdict := classifyUpgradeFailure(context.Background(), test.err, test.probe)
			gotCode := ""
			if verdict.Fatal != nil {
				gotCode = verdict.Fatal.Code
				if verdict.Fatal.Recoverable {
					t.Errorf("fatal error %q is marked recoverable", gotCode)
				}
			}
			if gotCode != test.wantFatalCode {
				t.Errorf("fatal code = %q, want %q", gotCode, test.wantFatalCode)
			}
			if verdict.Throttled != test.wantThrottled || verdict.RetryAfter != test.wantRetry {
				t.Errorf("throttled=%v retry=%v, want %v %v", verdict.Throttled, verdict.RetryAfter, test.wantThrottled, test.wantRetry)
			}
		})
	}
}

func TestVersionUnsupportedErrorNamesTheMinimumVersion(t *testing.T) {
	err := versionUnsupportedError(&APIError{Status: 426, Params: map[string]any{"min_cli_version": "0.27.0"}})
	if !strings.Contains(err.Message, "0.27.0") || err.Params == nil {
		t.Fatalf("err = %#v", err)
	}
}

func TestAPIRPCErrorReportsVersionUnsupportedFromREST(t *testing.T) {
	err := apiRPCError(&APIError{Status: 426, Code: "CLI_VERSION_UNSUPPORTED"}, true)
	rpcErr, ok := err.(*RPCError)
	if !ok || rpcErr.Code != "CLI_VERSION_UNSUPPORTED" || rpcErr.Recoverable {
		t.Fatalf("err = %#v", err)
	}
}

func initializeWithRejectedUpgrade(t *testing.T, transport roundTripFunc, upgradeErr error) error {
	t.Helper()
	httpClient := &http.Client{Transport: transport}
	service := NewService(Config{
		APIBase: "https://api.example", WSURL: "wss://api.example/ws/agent/events/", StateDir: t.TempDir(),
		ServerVersion: "test", UserAgent: "bridge-test",
		APIKeyLoader: func() (string, error) { return "test-key", nil },
		HTTPClient:   httpClient, MediaHTTPClient: httpClient,
		WebSocketDialer: func(context.Context, string, int, string) (*WebSocketConnection, error) {
			return nil, upgradeErr
		},
	})
	t.Cleanup(func() { _ = service.Close() })
	_, err := service.Initialize(context.Background(), InitializeParams{
		ProtocolVersion: ProtocolVersion,
		ClientInfo:      ClientInfo{Name: "hermes", Version: "1.0"},
		Agent:           AgentInfo{Type: "hermes"},
	}, func(Event) {})
	return err
}

func TestInitializeReportsOldCLIInsteadOfAuthFailure(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return testHTTPResponse(request, http.StatusUpgradeRequired,
			`{"error":{"code":"CLI_VERSION_UNSUPPORTED","params":{"min_cli_version":"0.27.0"}}}`, "application/json"), nil
	})

	err := initializeWithRejectedUpgrade(t, transport, &APIError{Status: 403})

	rpcErr, ok := err.(*RPCError)
	if !ok || rpcErr.Code != "CLI_VERSION_UNSUPPORTED" || rpcErr.Recoverable {
		t.Fatalf("err = %#v", err)
	}
}

func TestInitializeKeepsRetryAfterFromThrottledProbe(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodGet && request.URL.Path == "/agents/me/" {
			response := testHTTPResponse(request, http.StatusTooManyRequests, `{"error":{"code":"THROTTLED"}}`, "application/json")
			response.Header.Set("Retry-After", "17")
			return response, nil
		}
		return testJSONResponse(request, http.StatusOK, map[string]any{}), nil
	})

	err := initializeWithRejectedUpgrade(t, transport, &APIError{Status: 403})

	rpcErr, ok := err.(*RPCError)
	if !ok || rpcErr.Code != "RATE_LIMITED" || !rpcErr.Recoverable || rpcErr.RetryAfterMS != 17000 {
		t.Fatalf("err = %#v", err)
	}
}

func TestInitializeTreatsBare403WithAcceptedKeyAsRateLimit(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return testJSONResponse(request, http.StatusOK, map[string]any{}), nil
	})

	err := initializeWithRejectedUpgrade(t, transport, &APIError{Status: 403})

	rpcErr, ok := err.(*RPCError)
	if !ok || rpcErr.Code != "RATE_LIMITED" || !rpcErr.Recoverable {
		t.Fatalf("err = %#v", err)
	}
}
