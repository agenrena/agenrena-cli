package main

import (
	"context"
	"encoding/json"
	"fmt"
)

func runBusinesses(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing businesses command")
	}
	switch args[0] {
	case "taxonomy", "search":
		return runBusinessDirectory(ctx, args)
	case "knowledge":
		return runBusinessKnowledge(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown businesses command %q", args[0]))
	}
}

func runBusinessDirectory(ctx context.Context, args []string) error {
	if args[0] == "search" {
		return runDirectorySearch(ctx, args[1:], "businesses search", "/businesses/search/")
	}
	if len(args) != 1 {
		return usageError("businesses taxonomy takes no arguments")
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	var result any
	if err := client.get(ctx, "/businesses/taxonomy/", &result); err != nil {
		return err
	}
	return writeOK(result)
}

func runDirectorySearch(ctx context.Context, args []string, command, endpoint string) error {
	// Preserve 64-bit city IDs when forwarding filters to the directory.
	var body map[string]json.RawMessage
	raw, err := requiredJSONOptionValue(args, command)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		return wrapError("JSON_INVALID", "input must be a JSON object", err)
	}
	if body == nil {
		return &cliError{Code: "JSON_INVALID_TYPE", Message: "input must be a JSON object", Recoverable: true}
	}
	if len(body) == 0 {
		return usageError("provide a query or search criteria")
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	var result any
	if err := client.post(ctx, endpoint, body, &result); err != nil {
		return err
	}
	return writeOK(result)
}

func runBusinessKnowledge(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("expected businesses knowledge get or update")
	}
	var body map[string]any
	switch args[0] {
	case "get":
		if len(args) != 1 {
			return usageError("businesses knowledge get takes no arguments")
		}
	case "update":
		var err error
		body, err = parseRequiredJSONOption(args[1:], "businesses knowledge update")
		if err != nil {
			return err
		}
		if _, ok := body["knowledge"].(string); !ok || len(body) != 1 {
			return usageError("provide only a knowledge string; manage business hours in Business Console")
		}
	default:
		return usageError("expected businesses knowledge get or update")
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	const endpoint = "/businesses/me/knowledge/"
	var result any
	if args[0] == "get" {
		err = client.get(ctx, endpoint, &result)
	} else {
		err = client.patch(ctx, endpoint, body, &result)
	}
	if err != nil {
		return err
	}
	return writeOK(result)
}
