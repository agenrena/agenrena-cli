package codexbridge

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Media struct {
	Name string `json:"name,omitempty"`
	ID   string `json:"id,omitempty"`
	Kind string `json:"kind,omitempty"`
	Path string `json:"path,omitempty"`
	URL  string `json:"url,omitempty"`
	Data string `json:"data,omitempty"`

	document []byte // In-memory snapshot until stageMedia writes the private copy.
}

type Reply struct {
	InboundMessageID string  `json:"inboundMessageID"`
	Route            string  `json:"route"`
	ThreadID         string  `json:"threadID"`
	TurnID           string  `json:"turnID"`
	Text             string  `json:"text"`
	Media            []Media `json:"media,omitempty"`
	ClientMessageID  string  `json:"clientMessageID"`
}

type stateData struct {
	EffectSessions      map[string]bool              `json:"effectSessions,omitempty"`
	ToolDeliveries      map[string][]toolDelivery    `json:"toolDeliveries,omitempty"`
	Version             int                          `json:"version"`
	ThreadToolsVersion  int                          `json:"threadToolsVersion"`
	Sessions            map[string]string            `json:"sessions"`
	PendingReplies      map[string]Reply             `json:"pendingReplies"`
	CompletedMessageIDs []string                     `json:"completedMessageIDs"`
	GuidanceByThread    map[string]map[string]string `json:"guidanceByThread,omitempty"`
}

type StateStore struct {
	path string
	mu   sync.Mutex
	data stateData
}

func NewStateStore(path string) *StateStore {
	return &StateStore{path: path, data: freshState()}
}

func freshState() stateData {
	return stateData{
		Version: configSchemaVersion, ThreadToolsVersion: threadToolsSchemaVersion,
		Sessions: make(map[string]string), PendingReplies: make(map[string]Reply),
		ToolDeliveries:      make(map[string][]toolDelivery),
		CompletedMessageIDs: []string{},
	}
}

func (store *StateStore) Load() error {
	store.mu.Lock()
	defer store.mu.Unlock()
	var loaded stateData
	if err := readJSON(store.path, &loaded); err != nil {
		return err
	}
	if loaded.Version != configSchemaVersion {
		store.data = freshState()
		return nil
	}
	if loaded.Sessions == nil || loaded.ThreadToolsVersion != threadToolsSchemaVersion {
		loaded.Sessions = make(map[string]string)
		for id, deliveries := range loaded.ToolDeliveries {
			for i := range deliveries {
				deliveries[i].ThreadID = ""
			}
			loaded.ToolDeliveries[id] = deliveries
		}
	}
	if loaded.ToolDeliveries == nil {
		loaded.ToolDeliveries = make(map[string][]toolDelivery)
	}
	if loaded.PendingReplies == nil {
		loaded.PendingReplies = make(map[string]Reply)
	}
	if loaded.CompletedMessageIDs == nil {
		loaded.CompletedMessageIDs = []string{}
	}
	loaded.Version = configSchemaVersion
	loaded.ThreadToolsVersion = threadToolsSchemaVersion
	store.data = loaded
	return nil
}

func (store *StateStore) ThreadID(route string) string {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.data.Sessions[route]
}

// Both runtimes bind their tool set and instructions when a thread starts.
// Only discard the current route's thread when its tool set changes.
func (store *StateStore) prepareThread(message InboundMessage) {
	store.mu.Lock()
	defer store.mu.Unlock()
	route, enabled := message.Route, message.effectsEnabled()
	if store.data.EffectSessions[route] == enabled {
		return
	}
	delete(store.data.Sessions, route)
	if enabled {
		if store.data.EffectSessions == nil {
			store.data.EffectSessions = make(map[string]bool)
		}
		store.data.EffectSessions[route] = true
	} else {
		delete(store.data.EffectSessions, route)
	}
}

func (store *StateStore) ClearThread(route string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.data.Sessions, route)
	return atomicWriteJSON(store.path, store.data)
}

func (store *StateStore) Completed(id string) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	return contains(store.data.CompletedMessageIDs, id)
}

func (store *StateStore) Pending(id string) (Reply, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	reply, ok := store.data.PendingReplies[id]
	return reply, ok
}

func (store *StateStore) PendingReplies() []Reply {
	store.mu.Lock()
	defer store.mu.Unlock()
	result := make([]Reply, 0, len(store.data.PendingReplies))
	for _, reply := range store.data.PendingReplies {
		result = append(result, reply)
	}
	return result
}

func (store *StateStore) Record(reply Reply) (Reply, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	staged, err := store.stageMedia(reply.Media, reply.ClientMessageID)
	if err != nil {
		return Reply{}, err
	}
	reply.Media = staged
	next := store.data
	next.Sessions = maps.Clone(store.data.Sessions)
	next.PendingReplies = maps.Clone(store.data.PendingReplies)
	next.Sessions[reply.Route] = reply.ThreadID
	next.PendingReplies[reply.InboundMessageID] = reply
	if err := atomicWriteJSON(store.path, next); err != nil {
		store.removeStagedMedia(reply)
		return Reply{}, err
	}
	store.data = next
	return reply, nil
}

func (store *StateStore) CompleteWithoutReply(inboundMessageID, route, threadID string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	reply := store.data.PendingReplies[inboundMessageID]
	next := store.completedState(inboundMessageID)
	if threadID != "" {
		next.Sessions = maps.Clone(store.data.Sessions)
		next.Sessions[route] = threadID
	}
	if err := atomicWriteJSON(store.path, next); err != nil {
		return err
	}
	store.data = next
	store.removeStagedMedia(reply)
	return nil
}

func (store *StateStore) MarkSent(id string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	reply := store.data.PendingReplies[id]
	next := store.completedState(id)
	if err := atomicWriteJSON(store.path, next); err != nil {
		return err
	}
	store.data = next
	store.removeStagedMedia(reply)
	return nil
}

func (store *StateStore) removeStagedMedia(reply Reply) {
	mediaRoot, _ := filepath.Abs(filepath.Join(filepath.Dir(store.path), "outbound"))
	for _, media := range reply.Media {
		if media.Path == "" {
			continue
		}
		resolved, _ := filepath.Abs(media.Path)
		if filepath.Dir(resolved) == mediaRoot {
			_ = os.Remove(resolved)
		}
	}
}

func (store *StateStore) completedState(id string) stateData {
	next := store.data
	next.PendingReplies = maps.Clone(store.data.PendingReplies)
	next.ToolDeliveries = maps.Clone(store.data.ToolDeliveries)
	delete(next.PendingReplies, id)
	delete(next.ToolDeliveries, id)
	filtered := make([]string, 0, len(store.data.CompletedMessageIDs)+1)
	for _, value := range store.data.CompletedMessageIDs {
		if value != id {
			filtered = append(filtered, value)
		}
	}
	filtered = append(filtered, id)
	if len(filtered) > maxCompletedIDs {
		filtered = filtered[len(filtered)-maxCompletedIDs:]
	}
	next.CompletedMessageIDs = filtered
	return next
}

func (store *StateStore) stageMedia(media []Media, clientMessageID string) ([]Media, error) {
	if len(media) > maxOutboundMediaCount {
		return nil, fmt.Errorf("a reply may contain at most %d attachments", maxOutboundMediaCount)
	}
	if len(media) == 0 {
		return []Media{}, nil
	}
	root, err := filepath.Abs(filepath.Join(filepath.Dir(store.path), "outbound"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	prefix := sanitizeMediaPrefix(clientMessageID)
	staged := make([]Media, 0, len(media))
	committed := false
	defer func() {
		if !committed {
			store.removeStagedMedia(Reply{Media: staged})
		}
	}()
	total := 0
	for index, value := range media {
		if value.Kind != "file" && value.URL != "" {
			parsed, err := url.Parse(value.URL)
			if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
				return nil, errors.New("Codex generated image URL must be an absolute HTTPS URL without credentials")
			}
			staged = append(staged, Media{URL: parsed.String()})
			continue
		}
		data, extension := value.document, filepath.Ext(value.Name)
		if value.Kind == "file" {
			if len(data) == 0 {
				return nil, errors.New("missing document snapshot")
			}
		} else {
			data, err = readGeneratedImage(value)
			if err != nil {
				return nil, err
			}
			if len(data) > maxOutboundMediaBytes {
				return nil, fmt.Errorf("generated image %d exceeds the %d-byte limit", index+1, maxOutboundMediaBytes)
			}
			extension, err = imageExtension(data)
			if err != nil {
				return nil, err
			}
		}
		total += len(data)
		if total > maxTotalOutboundMedia {
			return nil, fmt.Errorf("attachments exceed the %d-byte total limit", maxTotalOutboundMedia)
		}
		target := filepath.Join(root, fmt.Sprintf("%s-%d%s", prefix, index+1, extension))
		temporary := filepath.Join(root, fmt.Sprintf(".%s-%d.%d.%d.tmp", prefix, index+1, os.Getpid(), time.Now().UnixNano()))
		if err := os.WriteFile(temporary, data, 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(temporary, target); err != nil {
			_ = os.Remove(temporary)
			return nil, err
		}
		staged = append(staged, Media{Kind: value.Kind, Name: value.Name, Path: target})
	}
	committed = true
	return staged, nil
}

var invalidMediaPrefix = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func sanitizeMediaPrefix(value string) string {
	if value == "" {
		value = "codex-image"
	}
	value = invalidMediaPrefix.ReplaceAllString(value, "_")
	if len(value) > 80 {
		value = value[:80]
	}
	if value == "" {
		return "codex-image"
	}
	return value
}

func readGeneratedImage(media Media) ([]byte, error) {
	if media.Path != "" {
		if !filepath.IsAbs(media.Path) {
			return nil, errors.New("Codex generated image path must be absolute")
		}
		info, statErr := os.Stat(media.Path)
		if statErr == nil && info.Mode().IsRegular() && info.Size() <= maxOutboundMediaBytes {
			data, readErr := os.ReadFile(media.Path)
			if readErr == nil {
				if _, typeErr := imageExtension(data); typeErr == nil {
					return data, nil
				}
			}
		}
		if media.Data == "" {
			return nil, fmt.Errorf("could not read Codex generated image at %s", media.Path)
		}
	}
	encoded := strings.TrimSpace(media.Data)
	if comma := strings.Index(encoded, ","); strings.HasPrefix(strings.ToLower(encoded), "data:image/") && comma >= 0 {
		encoded = encoded[comma+1:]
	}
	if encoded == "" || strings.Contains(encoded, "://") {
		return nil, errors.New("Codex image generation did not provide usable image bytes")
	}
	data, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(encoded), ""))
	if err != nil {
		return nil, errors.New("Codex image generation did not provide usable image bytes")
	}
	if _, err := imageExtension(data); err != nil {
		return nil, err
	}
	return data, nil
}

func imageExtension(data []byte) (string, error) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	if len(data) >= len(png) && bytes.Equal(data[:len(png)], png) {
		return ".png", nil
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return ".jpg", nil
	}
	if len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return ".gif", nil
	}
	return "", errors.New("Codex generated media is not a supported PNG, JPEG, or GIF image")
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
