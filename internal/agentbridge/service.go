package agentbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Config struct {
	APIBase           string
	WSURL             string
	StateDir          string
	ServerVersion     string
	UserAgent         string
	APIKeyLoader      func() (string, error)
	HTTPClient        *http.Client
	MediaHTTPClient   *http.Client
	AllowPrivateMedia bool
	AllowHTTPMedia    bool
	MaxBackoff        time.Duration
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	WebSocketDialer   func(context.Context, string, int, string) (*WebSocketConnection, error)
	RTCHelperPath     string
	RTCTempDir        string
}

type Service struct {
	config Config

	mu          sync.Mutex
	initialized bool
	closed      bool
	api         *APIClient
	media       *MediaStore
	lock        *CredentialLock
	socket      *WebSocketConnection
	ctx         context.Context
	cancel      context.CancelFunc
	notify      func(Event)
	fatal       chan *RPCError
	wg          sync.WaitGroup
	rtc         *RTCHelperManager
	replyTypes  map[string]replyTypes
	replyRoutes []string
}

func NewService(config Config) *Service {
	service := &Service{config: config, fatal: make(chan *RPCError, 1)}
	service.rtc = NewRTCHelperManager(RTCHelperManagerConfig{
		HelperPath: config.RTCHelperPath,
		TempDir:    config.RTCTempDir,
		Notify:     service.emit,
	})
	return service
}

func (service *Service) Initialize(ctx context.Context, params InitializeParams, notify func(Event)) (InitializeResult, error) {
	service.mu.Lock()
	if service.initialized {
		service.mu.Unlock()
		return InitializeResult{}, bridgeError("ALREADY_INITIALIZED", "bridge is already initialized", false)
	}
	if service.closed {
		service.mu.Unlock()
		return InitializeResult{}, bridgeError("INTERNAL_ERROR", "bridge is closed", false)
	}
	service.mu.Unlock()

	if params.ProtocolVersion != ProtocolVersion {
		return InitializeResult{}, bridgeError("PROTOCOL_UNSUPPORTED", fmt.Sprintf("protocol version %d is unsupported", params.ProtocolVersion), false)
	}
	if strings.TrimSpace(params.ClientInfo.Name) == "" || strings.TrimSpace(params.ClientInfo.Version) == "" {
		return InitializeResult{}, bridgeError("MESSAGE_INVALID", "clientInfo name and version are required", false)
	}
	if strings.TrimSpace(params.Agent.Type) == "" {
		return InitializeResult{}, bridgeError("MESSAGE_INVALID", "agent type is required", false)
	}
	if service.config.APIKeyLoader == nil {
		return InitializeResult{}, bridgeError("AUTH_REQUIRED", "Agenrena credential loader is unavailable", false)
	}
	apiKey, err := service.config.APIKeyLoader()
	if err != nil || strings.TrimSpace(apiKey) == "" {
		return InitializeResult{}, bridgeError("AUTH_REQUIRED", "not logged in; run `agenrena auth login`", false)
	}

	credentialLock, err := AcquireCredentialLock(service.config.StateDir, apiKey)
	if err != nil {
		return InitializeResult{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = credentialLock.Close()
		}
	}()

	media := NewMediaStore(filepath.Join(service.config.StateDir, "media"))
	media.AllowPrivateHosts = service.config.AllowPrivateMedia
	media.AllowHTTP = service.config.AllowHTTPMedia
	media.HTTPClient = service.config.MediaHTTPClient
	if err := media.Prepare(); err != nil {
		return InitializeResult{}, wrapBridgeError("MEDIA_INVALID", "could not prepare bridge media storage", false, err)
	}
	apiClient := &APIClient{
		BaseURL: strings.TrimRight(service.config.APIBase, "/"), APIKey: apiKey,
		UserAgent: service.config.UserAgent, HTTPClient: service.config.HTTPClient,
		MediaStore: media,
	}
	warnings := []string{}
	if err := apiClient.RegisterAgent(ctx, params.Agent); err != nil {
		if apiErr, ok := err.(*APIError); ok && isVersionUnsupported(apiErr) {
			return InitializeResult{}, versionUnsupportedError(apiErr)
		}
		if isAuthenticationError(err) {
			return InitializeResult{}, bridgeError("AUTH_INVALID", "Agenrena authentication was rejected", false)
		}
		warnings = append(warnings, "could not register agent metadata: "+err.Error())
	}

	if notify != nil {
		notify(Event{Method: "bridge/status", Params: Status{State: "connecting"}})
	}
	authenticatedURL, err := AuthenticatedWebSocketURL(service.config.WSURL, apiKey)
	if err != nil {
		return InitializeResult{}, bridgeError("INTERNAL_ERROR", err.Error(), false)
	}
	connectCtx, connectCancel := context.WithTimeout(ctx, 20*time.Second)
	socket, err := service.dialWebSocket(connectCtx, authenticatedURL)
	connectCancel()
	if err != nil {
		verdict := classifyUpgradeFailure(ctx, err, apiClient.ProbeAgent)
		if verdict.Fatal != nil {
			return InitializeResult{}, verdict.Fatal
		}
		if verdict.Throttled {
			throttled := wrapBridgeError("RATE_LIMITED", "Agenrena WebSocket connections are temporarily rate limited", true, err)
			throttled.RetryAfterMS = verdict.RetryAfter.Milliseconds()
			return InitializeResult{}, throttled
		}
		return InitializeResult{}, wrapBridgeError("NETWORK_ERROR", "could not connect to the Agenrena WebSocket", true, err)
	}

	serviceCtx, cancel := context.WithCancel(ctx)
	service.mu.Lock()
	service.initialized = true
	service.api = apiClient
	service.media = media
	service.lock = credentialLock
	service.socket = socket
	service.ctx = serviceCtx
	service.cancel = cancel
	service.notify = notify
	service.mu.Unlock()
	cleanup = false
	if notify != nil {
		notify(Event{Method: "bridge/status", Params: Status{State: "connected"}})
	}
	service.wg.Add(1)
	go service.connectionLoop(authenticatedURL, socket)

	return InitializeResult{
		ProtocolVersion: ProtocolVersion,
		ServerInfo:      ServerInfo{Name: "agenrena-agent-bridge", Version: service.config.ServerVersion},
		State:           "connected",
		Capabilities: ServerCapabilities{
			InboundMedia: true, OutboundMedia: true, OutboundFiles: true, OutboundLocations: true,
			MessageTypes: append(append([]string{}, InboundMessageTypes...), "batch"),
			Handoff:      true, Calls: true, TurnUpdates: true, PublicEvents: true, ContentGet: true, AssistantEffects: true,
		},
		Warnings: warnings,
	}, nil
}

func (service *Service) UpdateTurn(ctx context.Context, params TurnUpdateParams) (TurnUpdateResult, error) {
	route, err := DecodeRoute(params.Route)
	if err != nil {
		return TurnUpdateResult{}, err
	}
	conversationID := route.ConversationID
	source := route.Source
	if source == "" && conversationID != "" {
		source = "agenrena"
	}
	if source != "agenrena" || conversationID == "" {
		return TurnUpdateResult{Accepted: false}, nil
	}
	if err := validateTurnUpdate(params); err != nil {
		return TurnUpdateResult{}, err
	}

	service.mu.Lock()
	socket := service.socket
	initialized := service.initialized && !service.closed
	service.mu.Unlock()
	if !initialized || socket == nil {
		return TurnUpdateResult{}, bridgeError("NOT_INITIALIZED", "bridge is not connected", true)
	}

	payload := map[string]any{
		"conversation_id":     conversationID,
		"reply_to_message_id": emptyAsNil(params.ReplyTo),
		"turn_id":             params.TurnID,
		"sequence":            params.Sequence,
		"status":              params.Status,
		"stage":               params.Stage,
		"delta":               params.Delta,
		"message_id":          emptyAsNil(params.MessageID),
	}
	event := map[string]any{
		"domain":  "agent_turn",
		"action":  "update",
		"payload": payload,
	}
	if err := socket.SendJSON(ctx, event); err != nil {
		_ = socket.Close()
		return TurnUpdateResult{}, wrapBridgeError("NETWORK_ERROR", "could not publish Agent turn progress", true, err)
	}
	return TurnUpdateResult{Accepted: true}, nil
}

func validateTurnUpdate(params TurnUpdateParams) error {
	statuses := map[string]bool{
		"started": true, "thinking": true, "tool_running": true,
		"streaming": true, "retrying": true, "completed": true,
		"failed": true, "interrupted": true, "timeout": true,
	}
	if params.TurnID == "" || len(params.TurnID) > 128 {
		return bridgeError("MESSAGE_INVALID", "turnId is required and must not exceed 128 characters", false)
	}
	if params.Sequence < 1 {
		return bridgeError("MESSAGE_INVALID", "turn sequence must be positive", false)
	}
	if !statuses[params.Status] {
		return bridgeError("MESSAGE_INVALID", "turn status is unsupported", false)
	}
	if len(params.Stage) > 64 || len(params.Delta) > 2048 {
		return bridgeError("MESSAGE_INVALID", "turn update content is too large", false)
	}
	if params.Status == "completed" && params.MessageID == "" {
		return bridgeError("MESSAGE_INVALID", "completed turn update requires messageId", false)
	}
	return nil
}

func emptyAsNil(value string) any {
	if value == "" {
		return nil
	}
	return value
}

type replyTypes struct {
	file, location, effects bool
}

// SupportsReply uses the backend's channel metadata, never the message text.
func SupportsReply(capabilities map[string]any, kind string) bool {
	switch values := capabilities["supported_reply_types"].(type) {
	case []any:
		for _, item := range values {
			if item == kind {
				return true
			}
		}
	case []string:
		for _, item := range values {
			if item == kind {
				return true
			}
		}
	}
	return false
}

// A web chat uses the same route shape as a native conversation. Check the
// latest channel restrictions before a plugin can start a document upload.
// A trusted host may replay a durable send after restarting the stdio bridge,
// before the first inbound notification. The API still authorizes every send.
func (service *Service) rememberReplyTypes(message *IncomingMessage) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.replyTypes == nil {
		service.replyTypes = make(map[string]replyTypes)
	}
	// Keep the preflight cache bounded for long-lived business agents.
	const maxRoutes = 4096
	if _, known := service.replyTypes[message.Route]; !known {
		if len(service.replyRoutes) >= maxRoutes {
			delete(service.replyTypes, service.replyRoutes[0])
			service.replyRoutes = service.replyRoutes[1:]
		}
		service.replyRoutes = append(service.replyRoutes, message.Route)
	}
	service.replyTypes[message.Route] = replyTypes{
		file:     SupportsReply(message.Capabilities, "file"),
		location: SupportsReply(message.Capabilities, "location"),
		effects:  message.DelegationID == "" && SupportsEffects(message.Route, message.Capabilities),
	}
}

func (service *Service) Send(ctx context.Context, params SendParams) (SendResult, error) {
	service.mu.Lock()
	apiClient := service.api
	allowed, known := service.replyTypes[strings.TrimSpace(params.Route)]
	initialized := service.initialized && !service.closed
	service.mu.Unlock()
	if !initialized || apiClient == nil {
		return SendResult{}, bridgeError("NOT_INITIALIZED", "bridge is not initialized", false)
	}
	if known {
		if params.Location != nil && !allowed.location {
			return SendResult{}, bridgeError("CHANNEL_MESSAGE_TYPE_UNSUPPORTED", "this channel does not support locations", false)
		}
		for _, item := range params.Media {
			if item.Kind == "file" && !allowed.file {
				return SendResult{}, bridgeError("CHANNEL_MESSAGE_TYPE_UNSUPPORTED", "this channel does not support files", false)
			}
		}
	}
	return apiClient.SendMessage(ctx, params)
}

func (service *Service) Handoff(ctx context.Context, params HandoffParams) (HandoffResult, error) {
	service.mu.Lock()
	apiClient := service.api
	initialized := service.initialized && !service.closed
	service.mu.Unlock()
	if !initialized || apiClient == nil {
		return HandoffResult{}, bridgeError("NOT_INITIALIZED", "bridge is not initialized", false)
	}
	return apiClient.Handoff(ctx, params)
}

func (service *Service) AcceptCall(ctx context.Context, params AcceptCallParams) (AcceptCallResult, error) {
	service.mu.Lock()
	initialized := service.initialized && !service.closed
	service.mu.Unlock()
	if !initialized {
		return AcceptCallResult{}, bridgeError("NOT_INITIALIZED", "bridge is not initialized", false)
	}
	return service.rtcManager().Accept(ctx, params)
}

func (service *Service) LeaveCall(_ context.Context, params LeaveCallParams) (LeaveCallResult, error) {
	service.mu.Lock()
	initialized := service.initialized && !service.closed
	service.mu.Unlock()
	if !initialized {
		return LeaveCallResult{}, bridgeError("NOT_INITIALIZED", "bridge is not initialized", false)
	}
	return service.rtcManager().Leave(params.CallID, "local_leave")
}

func (service *Service) Fatal() <-chan *RPCError { return service.fatal }

func (service *Service) Close() error {
	service.mu.Lock()
	if service.closed {
		service.mu.Unlock()
		return nil
	}
	service.closed = true
	cancel, socket, credentialLock, rtc := service.cancel, service.socket, service.lock, service.rtc
	service.cancel, service.socket, service.lock = nil, nil, nil
	notify := service.notify
	service.mu.Unlock()
	if notify != nil {
		notify(Event{Method: "bridge/status", Params: Status{State: "stopping"}})
	}
	if cancel != nil {
		cancel()
	}
	if socket != nil {
		_ = socket.Close()
	}
	if rtc != nil {
		_ = rtc.Close()
	}
	service.wg.Wait()
	if credentialLock != nil {
		return credentialLock.Close()
	}
	return nil
}

func (service *Service) connectionLoop(authenticatedURL string, initial *WebSocketConnection) {
	defer service.wg.Done()
	socket := initial
	attempt := 0
	var minWait time.Duration
	for {
		_ = service.consumeConnection(socket)
		_ = socket.Close()
		service.clearSocket(socket)
		if service.contextDone() {
			return
		}
		attempt++
		backoff := service.reconnectDelay(attempt)
		if minWait > backoff {
			backoff = minWait
		}
		minWait = 0
		service.emit(Event{Method: "bridge/status", Params: Status{
			State: "reconnecting", Attempt: attempt, RetryInMS: backoff.Milliseconds(),
		}})
		if err := waitContext(service.ctx, backoff); err != nil {
			return
		}
		connectCtx, cancel := context.WithTimeout(service.ctx, 20*time.Second)
		next, dialErr := service.dialWebSocket(connectCtx, authenticatedURL)
		cancel()
		if dialErr != nil {
			var probe func(context.Context) error
			if service.api != nil {
				probe = service.api.ProbeAgent
			}
			probeCtx, probeCancel := context.WithTimeout(service.ctx, 20*time.Second)
			verdict := classifyUpgradeFailure(probeCtx, dialErr, probe)
			probeCancel()
			minWait = verdict.RetryAfter
			if fatal := verdict.Fatal; fatal != nil {
				service.emit(Event{Method: "bridge/status", Params: Status{State: "fatal", Error: fatal}})
				select {
				case service.fatal <- fatal:
				default:
				}
				return
			}
			log.Printf("Agenrena Agent Bridge WebSocket reconnect failed: %v", dialErr)
			continue
		}
		attempt = 0
		socket = next
		service.setSocket(socket)
		service.emit(Event{Method: "bridge/status", Params: Status{State: "connected"}})
	}
}

func (service *Service) dialWebSocket(ctx context.Context, rawURL string) (*WebSocketConnection, error) {
	if service.config.WebSocketDialer != nil {
		return service.config.WebSocketDialer(ctx, rawURL, 2*1024*1024, service.config.UserAgent)
	}
	return DialWebSocket(ctx, rawURL, 2*1024*1024, service.config.UserAgent)
}

func (service *Service) consumeConnection(socket *WebSocketConnection) error {
	heartbeatInterval := service.config.HeartbeatInterval
	if heartbeatInterval <= 0 {
		heartbeatInterval = 15 * time.Second
	}
	heartbeatTimeout := service.config.HeartbeatTimeout
	if heartbeatTimeout <= 0 {
		heartbeatTimeout = 20 * time.Second
	}
	heartbeatDone := make(chan struct{})
	defer close(heartbeatDone)
	go func() {
		heartbeats := time.NewTicker(heartbeatInterval)
		defer heartbeats.Stop()
		for {
			select {
			case <-heartbeats.C:
				heartbeatCtx, cancel := context.WithTimeout(service.ctx, heartbeatTimeout)
				err := socket.SendJSON(heartbeatCtx, map[string]string{"type": "heartbeat"})
				cancel()
				if err != nil {
					log.Printf("bridge heartbeat send failed at=%s", time.Now().UTC().Format(time.RFC3339Nano))
					_ = socket.Close()
					return
				}
				log.Printf("bridge heartbeat sent sent_at=%s", time.Now().UTC().Format(time.RFC3339Nano))
			case <-heartbeatDone:
				return
			case <-service.ctx.Done():
				return
			}
		}
	}()
	for {
		readCtx, cancel := context.WithTimeout(service.ctx, heartbeatInterval+heartbeatTimeout)
		raw, err := socket.ReceiveEvent(readCtx)
		cancel()
		if err != nil {
			return err
		}
		if raw == nil {
			continue
		}
		var payload map[string]any
		if json.Unmarshal(raw, &payload) != nil || payload == nil {
			log.Printf("ignored a non-JSON or non-object Agenrena WebSocket event")
			continue
		}
		if valueString(payload["type"]) == "heartbeat_ack" {
			continue
		}
		callEvent, handled, err := normalizeCallEvent(payload)
		if err != nil {
			log.Printf("ignored an invalid Agenrena call event: %v", err)
			continue
		}
		if handled {
			if callEvent != nil {
				switch params := callEvent.Params.(type) {
				case IncomingCall:
					route, routeErr := EncodeRoute(Route{ConversationID: params.ConversationID})
					if routeErr != nil {
						log.Printf("ignored an invalid Agenrena call route: %v", routeErr)
						continue
					}
					service.rtcManager().Remember(params)
					params.Route = route
					params.RTC.ParticipantToken = ""
					service.emit(Event{Method: callEvent.Method, Params: params})
				case CancelledCall:
					log.Printf("call %s received remote calls/cancelled event", params.CallID)
					service.rtcManager().Cancel(params.CallID)
					service.emit(*callEvent)
				}
			}
			continue
		}
		message, err := service.normalizeIncoming(service.ctx, payload)
		if err != nil {
			log.Printf("ignored an invalid Agenrena WebSocket event: %v", err)
			continue
		}
		if message != nil {
			service.rememberReplyTypes(message)
			service.emit(Event{Method: "messages/received", Params: message})
		}
	}
}

func (service *Service) rtcManager() *RTCHelperManager {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.rtc == nil {
		service.rtc = NewRTCHelperManager(RTCHelperManagerConfig{
			HelperPath: service.config.RTCHelperPath,
			TempDir:    service.config.RTCTempDir,
			Notify:     service.emit,
		})
	}
	return service.rtc
}

func normalizeCallEvent(event map[string]any) (*Event, bool, error) {
	if valueString(event["domain"]) != "calls" {
		return nil, false, nil
	}
	action := valueString(event["action"])
	if action != "incoming" && action != "cancelled" {
		return nil, true, nil
	}
	payload, ok := event["payload"].(map[string]any)
	if !ok {
		return nil, true, fmt.Errorf("%s payload is missing", action)
	}
	callID := valueString(payload["call_id"])
	if callID == "" {
		return nil, true, fmt.Errorf("%s call_id is missing", action)
	}
	if action == "cancelled" {
		return &Event{Method: "calls/cancelled", Params: CancelledCall{CallID: callID}}, true, nil
	}

	conversationID := valueString(payload["conversation_id"])
	if conversationID == "" {
		return nil, true, fmt.Errorf("incoming conversation_id is missing")
	}
	expiresAt := valueString(payload["expires_at"])
	if expiresAt == "" {
		return nil, true, fmt.Errorf("incoming expires_at is missing")
	}
	rtc, ok := payload["rtc"].(map[string]any)
	if !ok {
		return nil, true, fmt.Errorf("incoming rtc payload is missing")
	}
	serverURL := valueString(rtc["server_url"])
	if serverURL == "" {
		return nil, true, fmt.Errorf("incoming rtc server_url is missing")
	}
	participantToken := valueString(rtc["participant_token"])
	if participantToken == "" {
		return nil, true, fmt.Errorf("incoming rtc participant_token is missing")
	}
	var caller *Sender
	if callerValue, ok := payload["caller"].(map[string]any); ok {
		callerID := strings.TrimSpace(valueString(callerValue["id"]))
		if callerID != "" {
			caller = &Sender{
				ID: callerID,
				Name: firstNonEmpty(
					valueString(callerValue["display_name"]),
					valueString(callerValue["name"]),
				),
			}
		}
	}
	return &Event{
		Method: "calls/incoming",
		Params: IncomingCall{
			CallID: callID, ConversationID: conversationID, Caller: caller, ExpiresAt: expiresAt,
			RTC: CallRTC{ServerURL: serverURL, ParticipantToken: participantToken},
		},
	}, true, nil
}

func (service *Service) normalizeIncoming(ctx context.Context, payload map[string]any) (*IncomingMessage, error) {
	messageType := valueString(payload["message_type"])
	if messageType == "batch" {
		return service.normalizeBatch(ctx, payload)
	}
	if messageType == "" {
		return nil, nil
	}
	messageID := valueString(payload["id"])
	if messageID == "" {
		return nil, fmt.Errorf("message id is missing")
	}
	route := Route{
		ChatID: valueString(payload["chat_id"]), ConversationID: valueString(payload["conversation_id"]),
		Source: valueString(payload["source"]), Version: 1,
	}
	routeValue, err := EncodeRoute(route)
	if err != nil {
		return nil, err
	}
	senderValue, _ := payload["sender"].(map[string]any)
	senderID := valueString(senderValue["id"])
	if senderID == "" {
		return nil, fmt.Errorf("sender id is missing")
	}
	senderName := firstNonEmpty(valueString(senderValue["display_name"]), valueString(senderValue["name"]))

	rawMedia := inboundMediaFromPayload(payload, messageType)
	media, err := service.media.Materialize(ctx, messageID, rawMedia)
	if err != nil {
		if messageType != "video" && messageType != "file" {
			return nil, err
		}
		// A missing preview or document must not cost the agent the message itself.
		log.Printf("%s %s media unavailable: %v", messageType, messageID, err)
		media = nil
	}
	contextItems, err := service.normalizeContext(ctx, messageID, payload["context"])
	if err != nil {
		return nil, err
	}
	text := inboundText(messageType, payload, len(media) > 0)
	if text == "" && len(media) == 0 {
		return nil, nil
	}
	var replyTo any
	if value := valueString(payload["reply_to_message_id"]); value != "" {
		replyTo = value
	}
	message := &IncomingMessage{
		ID: messageID, Route: routeValue, MessageType: messageType,
		Sender: &Sender{ID: senderID, Name: senderName}, Text: text,
		Media: media, ReplyTo: replyTo, Context: contextItems,
		CreatedAt: valueString(payload["created_at"]),
	}
	copyInboundDetails(message, payload)
	return message, nil
}

func inboundMediaFromPayload(payload map[string]any, messageType string) []rawInboundMedia {
	result := []rawInboundMedia{}
	if images, ok := payload["images"].([]any); ok {
		for _, value := range images {
			imageValue, ok := value.(map[string]any)
			if !ok || valueString(imageValue["url"]) == "" {
				continue
			}
			result = append(result, rawInboundMedia{
				ID: valueString(imageValue["id"]), Kind: "image", URL: valueString(imageValue["url"]), MIMEType: valueString(imageValue["mime_type"]),
				Width: intValue(imageValue["width"]), Height: intValue(imageValue["height"]),
			})
		}
	}
	if messageType == "sticker" {
		if sticker, ok := payload["sticker"].(map[string]any); ok {
			if imageURL := valueString(sticker["image_url"]); imageURL != "" {
				result = append(result, rawInboundMedia{Kind: "sticker", URL: imageURL, MIMEType: "image/png"})
			}
		}
	}
	if messageType == "file" {
		if file, ok := payload["file"].(map[string]any); ok {
			name := firstNonEmpty(valueString(file["name"]), valueString(payload["text"]))
			if _, _, supported := inboundFileType(name); supported && valueString(file["url"]) != "" {
				result = append(result, rawInboundMedia{Kind: "file", Name: name, URL: valueString(file["url"])})
			}
		}
	}
	// Agents cannot watch video; the backend-generated thumbnail stands in.
	if messageType == "video" {
		if file, ok := payload["file"].(map[string]any); ok {
			if thumbnailURL := valueString(file["thumbnail_url"]); thumbnailURL != "" {
				result = append(result, rawInboundMedia{Kind: "video_thumbnail", URL: thumbnailURL, MIMEType: "image/jpeg"})
			}
		}
	}
	return result
}

func (service *Service) normalizeContext(ctx context.Context, messageID string, raw any) ([]ContextItem, error) {
	contextValue, ok := raw.(map[string]any)
	if !ok {
		return []ContextItem{}, nil
	}
	values, ok := contextValue["items"].([]any)
	if !ok {
		return []ContextItem{}, nil
	}
	result := make([]ContextItem, 0, len(values))
	for index, value := range values {
		item, ok := value.(map[string]any)
		if !ok {
			continue
		}
		metadata, _ := item["metadata"].(map[string]any)
		messageType := valueString(metadata["message_type"])
		if messageType == "" {
			messageType = "text"
		}
		mediaPayload := map[string]any{"images": item["media"]}
		mediaSources := inboundMediaFromPayload(mediaPayload, messageType)
		media, err := service.media.Materialize(ctx, fmt.Sprintf("%s-context-%d", messageID, index+1), mediaSources)
		if err != nil {
			return nil, err
		}
		result = append(result, ContextItem{
			Label: valueString(item["label"]), MessageType: messageType,
			Text:  firstNonEmpty(valueString(item["content"]), valueString(item["text"])),
			Media: media, Metadata: map[string]any{"message_type": messageType},
		})
	}
	return result, nil
}

func AuthenticatedWebSocketURL(rawURL, apiKey string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "ws" && parsed.Scheme != "wss") {
		return "", fmt.Errorf("WebSocket URL must be an absolute ws:// or wss:// URL")
	}
	query := parsed.Query()
	query.Set("token", apiKey)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func DeriveWebSocketURL(apiBase string) (string, error) {
	parsed, err := url.Parse(apiBase)
	if err != nil || parsed.Hostname() == "" {
		return "", fmt.Errorf("Agenrena API base must be an absolute URL")
	}
	switch parsed.Scheme {
	case "https":
		parsed.Scheme = "wss"
	case "http":
		if !isLoopbackHost(parsed.Hostname()) {
			return "", fmt.Errorf("insecure Agenrena API base is only allowed for loopback hosts")
		}
		parsed.Scheme = "ws"
	default:
		return "", fmt.Errorf("Agenrena API base must use HTTP or HTTPS")
	}
	parsed.Path, parsed.RawPath, parsed.RawQuery, parsed.Fragment = "/ws/agent/events/", "", "", ""
	return parsed.String(), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isAuthenticationError(err error) bool {
	if apiErr, ok := err.(*APIError); ok {
		return apiErr.Status == 401 || apiErr.Status == 403
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "http 401") || strings.Contains(text, "http 403")
}

func intValue(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case json.Number:
		result, _ := typed.Int64()
		return int(result)
	default:
		return 0
	}
}

func (service *Service) emit(event Event) {
	service.mu.Lock()
	notify := service.notify
	service.mu.Unlock()
	if notify != nil {
		notify(event)
	}
}

func (service *Service) reconnectDelay(attempt int) time.Duration {
	maximum := service.config.MaxBackoff
	if maximum <= 0 {
		maximum = 30 * time.Second
	}
	delay := time.Second
	for index := 1; index < attempt && delay < maximum; index++ {
		delay *= 2
	}
	if delay > maximum {
		delay = maximum
	}
	jitterMax := delay / 5
	if jitterMax > time.Second {
		jitterMax = time.Second
	}
	if jitterMax > 0 {
		delay += time.Duration(rand.Int63n(int64(jitterMax)))
	}
	if delay > maximum {
		return maximum
	}
	return delay
}

func (service *Service) contextDone() bool {
	service.mu.Lock()
	ctx := service.ctx
	service.mu.Unlock()
	return ctx == nil || ctx.Err() != nil
}

func (service *Service) setSocket(socket *WebSocketConnection) {
	service.mu.Lock()
	if !service.closed {
		service.socket = socket
	}
	service.mu.Unlock()
}

func (service *Service) clearSocket(socket *WebSocketConnection) {
	service.mu.Lock()
	if service.socket == socket {
		service.socket = nil
	}
	service.mu.Unlock()
}
