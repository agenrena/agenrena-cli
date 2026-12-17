package agentbridge

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
)

// InboundMessageTypes are the single-message types the bridge renders for an
// agent. Any other type is still delivered as a described message: dropping
// it would leave the sender waiting on an agent that never saw the message.
var InboundMessageTypes = []string{
	"text", "image", "sticker", "showcase", "audio", "video", "file", "location", "gift", "share",
}

// inboundText is what the agent reads. For audio, video, and files the
// backend's text is only a file name, so it is replaced with a description.
// hasMedia reports a downloaded video thumbnail or document.
func inboundText(messageType string, payload map[string]any, hasMedia bool) string {
	text := valueString(payload["text"])
	metadata, _ := payload["metadata"].(map[string]any)
	file, _ := payload["file"].(map[string]any)
	switch messageType {
	case "text", "image", "sticker", "showcase":
		return text
	case "audio":
		if transcript := strings.TrimSpace(valueString(metadata["transcript"])); transcript != "" {
			return fmt.Sprintf("[Voice message%s, transcribed] %s", durationSuffix(file), transcript)
		}
		return fmt.Sprintf("[Voice message%s; transcript unavailable]", durationSuffix(file))
	case "video":
		if hasMedia {
			return fmt.Sprintf("[Video%s] The attached image is a single frame from this video, not a separate photo. The video itself is not available.", durationSuffix(file))
		}
		return fmt.Sprintf("[Video%s; preview unavailable]", durationSuffix(file))
	case "file":
		name := firstNonEmpty(valueString(file["name"]), text)
		details := []string{}
		// The backend records every upload as application/octet-stream.
		if mimeType := valueString(file["mime_type"]); mimeType != "" && mimeType != "application/octet-stream" {
			details = append(details, mimeType)
		}
		if size := intValue(file["size_bytes"]); size > 0 {
			details = append(details, formatBytes(size))
		}
		if len(details) > 0 {
			name += " (" + strings.Join(details, ", ") + ")"
		}
		if hasMedia {
			return fmt.Sprintf("[File: %s]", name)
		}
		return fmt.Sprintf("[File: %s] The file content is not available.", name)
	case "location":
		return locationText(text, metadata)
	case "gift":
		gift, _ := metadata["gift"].(map[string]any)
		creator, _ := gift["creator"].(map[string]any)
		line := fmt.Sprintf("[Gift: %s", firstNonEmpty(valueString(gift["name"]), "unknown"))
		if name := firstNonEmpty(valueString(creator["display_name"]), valueString(creator["name"])); name != "" {
			line += " by " + name
		}
		line += "]"
		if greeting := strings.TrimSpace(valueString(gift["greeting"])); greeting != "" {
			line += " " + greeting
		}
		return line
	case "share":
		share, _ := metadata["share"].(map[string]any)
		item := ShareSnapshot(share)
		line := fmt.Sprintf("[Shared %s: %s]", firstNonEmpty(item["kind"], "item"), firstNonEmpty(item["title"], "untitled"))
		if description := item["description"]; description != "" {
			line += " " + description
		}
		title, link := item["title"], item["url"]
		// Keep the existing summary and link, adding only the kind-specific details.
		for _, key := range []string{"kind", "title", "description", "url"} {
			delete(item, key)
		}
		if len(item) > 0 {
			details, _ := json.Marshal(item)
			line += "\n" + string(details)
		}
		if text == title+"\n"+link {
			text = link
		}
		if text != "" {
			line += "\n" + text
		}
		if link != "" && !strings.Contains(text, link) {
			line += "\n" + link
		}
		return line
	default:
		if text == "" {
			return fmt.Sprintf("[Unsupported %s message]", messageType)
		}
		return fmt.Sprintf("[%s message] %s", messageType, text)
	}
}

func locationText(label string, metadata map[string]any) string {
	location, _ := metadata["location"].(map[string]any)
	lines := []string{"[Location] " + firstNonEmpty(valueString(location["label"]), label)}
	if address := valueString(location["address"]); address != "" {
		lines = append(lines, "Address: "+address)
	}
	latitude, latOK := location["latitude"].(float64)
	longitude, lngOK := location["longitude"].(float64)
	if latOK && lngOK {
		coordinates := fmt.Sprintf("%.6f,%.6f", latitude, longitude)
		lines = append(lines, "Coordinates: "+coordinates)
		query := url.Values{"api": {"1"}, "query": {coordinates}}
		if placeID := valueString(location["google_place_id"]); placeID != "" {
			query.Set("query_place_id", placeID)
		}
		lines = append(lines, "Map: https://www.google.com/maps/search/?"+query.Encode())
	}
	return strings.Join(lines, "\n")
}

func durationSuffix(file map[string]any) string {
	milliseconds := intValue(file["duration_ms"])
	if milliseconds <= 0 {
		return ""
	}
	return fmt.Sprintf(", %ds", int(math.Round(float64(milliseconds)/1000)))
}

func formatBytes(size int) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%d B", size)
	}
}
