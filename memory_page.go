package main

import (
	"context"
	"fmt"
)

// The authenticated Agent selects the personal or business page on the server.
func runMemoryPage(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing memories page command")
	}
	switch args[0] {
	case "get":
		if len(args) > 1 {
			return usageError(fmt.Sprintf("unknown memories page get option %q", args[1]))
		}
		client, err := authenticatedClient()
		if err != nil {
			return err
		}
		page, err := memoryPageGetRequest(ctx, client)
		if err != nil {
			return err
		}
		return writeOK(map[string]any{"page": page})
	case "edit":
		body, err := parseRequiredJSONOption(args[1:], "memories page edit")
		if err != nil {
			return err
		}
		client, err := authenticatedClient()
		if err != nil {
			return err
		}
		page, err := memoryPageEditRequest(ctx, client, body)
		if err != nil {
			return err
		}
		return writeOK(map[string]any{"page": page})
	default:
		return usageError(fmt.Sprintf("unknown memories page command %q", args[0]))
	}
}

func memoryPageGetRequest(ctx context.Context, client *APIClient) (map[string]any, error) {
	var page map[string]any
	err := client.get(ctx, "/memories/page/", &page)
	return page, err
}

func memoryPageEditRequest(ctx context.Context, client *APIClient, body map[string]any) (map[string]any, error) {
	var page map[string]any
	err := client.post(ctx, "/memories/page/edit/", body, &page)
	return page, err
}
