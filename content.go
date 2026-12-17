package main

import (
	"context"
	"strings"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

func contentGet(ctx context.Context, args []string) error {
	query := map[string]any{}
	for i := 0; i < len(args); i++ {
		option := args[i]
		switch option {
		case "--url", "--type", "--id":
			key := strings.TrimPrefix(option, "--")
			if _, exists := query[key]; exists {
				return usageError(option + " may only be provided once")
			}
			value, next, err := requiredOptionValue(args, i)
			if err != nil {
				return err
			}
			query[key] = strings.TrimSpace(value)
			i = next
		default:
			return usageError("unknown content get option " + option)
		}
	}
	if err := agentbridge.ValidateContentQuery(query); err != nil {
		return usageError(err.Error())
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	var result map[string]any
	if err := client.post(ctx, agentbridge.ContentPath, query, &result); err != nil {
		return err
	}
	if err := agentbridge.ValidateContentResult(result); err != nil {
		return apiError("API_RESPONSE_INVALID", err.Error(), false)
	}
	return writeOK(result)
}
