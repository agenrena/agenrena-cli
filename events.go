package main

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/agenrena/agenrena-cli/internal/agentbridge"
)

func runEvents(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing events command")
	}
	switch args[0] {
	case "search":
		return eventsSearch(ctx, args[1:])
	case "public":
		return eventsPublic(ctx, args[1:])
	case "list":
		return eventsList(ctx, args[1:])
	case "get":
		return eventsGet(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown events command %q", args[0]))
	}
}

func eventsSearch(ctx context.Context, args []string) error {
	return runDirectorySearch(ctx, args, "events search", "/public-events/search/")
}

func eventListQuery(args []string) (url.Values, error) {
	query := url.Values{}
	var start, end time.Time
	for i := 0; i < len(args); i++ {
		option := args[i]
		if option != "--start" && option != "--end" {
			return nil, usageError(fmt.Sprintf("unknown events list option %q", option))
		}
		key := strings.TrimPrefix(option, "--")
		if query.Has(key) {
			return nil, usageError(option + " may only be provided once")
		}
		value, next, err := requiredOptionValue(args, i)
		if err != nil {
			return nil, err
		}
		value = strings.TrimSpace(value)
		instant, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return nil, usageError(option + " must be an RFC3339 datetime with a timezone")
		}
		if option == "--start" {
			start = instant
		} else {
			end = instant
		}
		query.Set(key, value)
		i = next
	}
	if !query.Has("start") || !query.Has("end") {
		return nil, usageError("--start and --end are required")
	}
	if !end.After(start) {
		return nil, usageError("--end must be later than --start")
	}
	if end.Sub(start) > 92*24*time.Hour {
		return nil, usageError("events list range cannot exceed 92 days")
	}
	return query, nil
}

func eventsList(ctx context.Context, args []string) error {
	query, err := eventListQuery(args)
	if err != nil {
		return err
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	// 500 descriptions of 2,000 characters each can exceed the usual 2 MiB.
	client.maxResponseBytes = 8 << 20
	var events []map[string]any
	if err := client.get(ctx, "/events/?"+query.Encode(), &events); err != nil {
		return err
	}
	return writeOK(map[string]any{"events": events})
}

func eventsGet(ctx context.Context, args []string) error {
	if len(args) != 2 || args[0] != "--event-id" {
		return usageError("events get requires exactly one --event-id <uuid>")
	}
	id := strings.ToLower(strings.TrimSpace(args[1]))
	if !uuidPattern.MatchString(id) {
		return usageError("--event-id must be a UUID")
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	var event map[string]any
	if err := client.get(ctx, "/events/"+id+"/", &event); err != nil {
		return err
	}
	return writeOK(map[string]any{"event": event})
}

func eventsPublic(ctx context.Context, args []string) error {
	filters := map[string]any{}
	for i := 0; i < len(args); i++ {
		option := args[i]
		switch option {
		case "--start", "--end", "--query", "--offset":
		default:
			return usageError(fmt.Sprintf("unknown events public option %q", option))
		}
		key := strings.TrimPrefix(option, "--")
		if _, ok := filters[key]; ok {
			return usageError(option + " may only be provided once")
		}
		value, next, err := requiredOptionValue(args, i)
		if err != nil {
			return err
		}
		if key == "offset" {
			offset, err := strconv.Atoi(value)
			if err != nil {
				return usageError("--offset must be an integer")
			}
			filters[key] = offset
		} else {
			filters[key] = value
		}
		i = next
	}
	path, err := agentbridge.PublicEventsPath(filters)
	if err != nil {
		return usageError(err.Error())
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	var page map[string]any
	if err := client.get(ctx, path, &page); err != nil {
		return err
	}
	return writeOK(page)
}
