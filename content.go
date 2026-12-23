package main

import (
	"context"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

func contentGet(ctx context.Context, args []string) error {
	query, err := parseRequiredJSONOption(args, "content get")
	if err != nil {
		return err
	}
	batch, err := agentbridge.ValidateContentQuery(query)
	if err != nil {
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
	if err := batch.ValidateResult(result); err != nil {
		return apiError("API_RESPONSE_INVALID", err.Error(), false)
	}
	return writeOK(result)
}
