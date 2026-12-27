package main

import (
	"context"
	"fmt"
	"strings"
)

func runSuggestions(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing suggestions command")
	}
	switch args[0] {
	case "send":
		return suggestionsSend(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown suggestions command %q", args[0]))
	}
}

func suggestionsSend(ctx context.Context, args []string) error {
	body, err := suggestionBody(args)
	if err != nil {
		return err
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	result, err := suggestionSendRequest(ctx, client, body)
	if err != nil {
		return err
	}
	return writeOK(result)
}

func suggestionBody(args []string) (map[string]any, error) {
	if len(args) > 0 && args[0] == "--json" {
		body, err := parseRequiredJSONOption(args, "suggestions send")
		if err != nil {
			return nil, err
		}
		id, _ := body["check_id"].(string)
		if strings.TrimSpace(id) == "" {
			return nil, usageError("business checks require check_id")
		}
		return body, nil
	}
	text, err := parseSuggestionSendArgs(args)
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": text}, nil
}

func parseSuggestionSendArgs(args []string) (string, error) {
	text, seen := "", false
	for i := 0; i < len(args); i++ {
		if args[i] != "--text" {
			return "", usageError(fmt.Sprintf("unknown suggestions send option %q", args[i]))
		}
		if seen {
			return "", usageError("--text may only be provided once")
		}
		value, next, err := requiredOptionValue(args, i)
		if err != nil {
			return "", err
		}
		text, seen, i = strings.TrimSpace(value), true, next
	}
	if text == "" {
		return "", usageError("--text is required")
	}
	return text, nil
}

func suggestionSendRequest(ctx context.Context, client *APIClient, body map[string]any) (map[string]any, error) {
	var result map[string]any
	err := client.post(ctx, "/suggestions/", body, &result)
	return result, err
}
