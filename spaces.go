package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

func runSpaces(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing spaces command")
	}
	switch args[0] {
	case "list":
		return spacesList(ctx, args[1:])
	case "get":
		return spacesGet(ctx, args[1:])
	case "posts":
		return runSpacePosts(ctx, args[1:])
	case "notes":
		return runSpaceNotes(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown spaces command %q", args[0]))
	}
}

func runSpacePosts(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing spaces posts command")
	}
	switch args[0] {
	case "list":
		return spacePostsList(ctx, args[1:])
	default:
		return usageError(fmt.Sprintf("unknown spaces posts command %q", args[0]))
	}
}

func spacesList(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usageError("spaces list does not accept arguments")
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	spaces, err := spacesListRequest(ctx, client)
	if err != nil {
		return err
	}
	return writeOK(map[string]any{"spaces": spaces})
}

func spacesGet(ctx context.Context, args []string) error {
	spaceID, err := parseSpaceIDArgs(args, "get")
	if err != nil {
		return err
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	space, err := spaceGetRequest(ctx, client, spaceID)
	if err != nil {
		return err
	}
	return writeOK(map[string]any{"space": space})
}

type spacePostsListOptions struct {
	spaceID string
	after   string
	cursor  string
}

func parseSpacePostsListArgs(args []string) (*spacePostsListOptions, error) {
	opts := &spacePostsListOptions{}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		option := args[i]
		switch option {
		case "--space-id", "--after", "--cursor":
			if seen[option] {
				return nil, usageError(option + " may only be provided once")
			}
			value, next, err := requiredOptionValue(args, i)
			if err != nil {
				return nil, err
			}
			value = strings.TrimSpace(value)
			if value == "" {
				return nil, usageError(option + " must not be empty")
			}
			switch option {
			case "--space-id":
				opts.spaceID = value
			case "--after":
				if _, err := time.Parse(time.RFC3339, value); err != nil {
					return nil, usageError("--after must be an RFC3339 datetime")
				}
				opts.after = value
			case "--cursor":
				opts.cursor = value
			}
			seen[option] = true
			i = next
		default:
			return nil, usageError(fmt.Sprintf("unknown spaces posts list option %q", args[i]))
		}
	}
	if err := validateSpaceUUID("--space-id", opts.spaceID); err != nil {
		return nil, err
	}
	return opts, nil
}

func (o *spacePostsListOptions) endpoint() string {
	endpoint := fmt.Sprintf("/spaces/%s/posts/", o.spaceID)
	query := url.Values{}
	if o.after != "" {
		query.Set("after", o.after)
	}
	if o.cursor != "" {
		query.Set("cursor", o.cursor)
	}
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	return endpoint
}

func spacePostsList(ctx context.Context, args []string) error {
	opts, err := parseSpacePostsListArgs(args)
	if err != nil {
		return err
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	posts, err := spacePostsListRequest(ctx, client, opts)
	if err != nil {
		return err
	}
	return writeOK(map[string]any{"posts": posts})
}

func runSpaceNotes(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("missing spaces notes command")
	}
	command := args[0]
	var extraOption string
	switch command {
	case "list":
		extraOption = "--cursor"
	case "get":
		extraOption = "--note-id"
	default:
		return usageError(fmt.Sprintf("unknown spaces notes command %q", command))
	}
	options := map[string]string{}
	for i := 1; i < len(args); i++ {
		option := args[i]
		if option != "--space-id" && option != extraOption {
			return usageError(fmt.Sprintf("unknown spaces notes %s option %q", command, option))
		}
		if _, seen := options[option]; seen {
			return usageError(option + " may only be provided once")
		}
		value, next, err := requiredOptionValue(args, i)
		if err != nil {
			return err
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return usageError(option + " must not be empty")
		}
		options[option] = value
		i = next
	}
	if err := validateSpaceUUID("--space-id", options["--space-id"]); err != nil {
		return err
	}

	endpoint := fmt.Sprintf("/spaces/%s/notes/", options["--space-id"])
	key := "notes"
	if command == "get" {
		if err := validateSpaceUUID("--note-id", options["--note-id"]); err != nil {
			return err
		}
		endpoint += options["--note-id"] + "/"
		key = "note"
	} else if cursor := options["--cursor"]; cursor != "" {
		endpoint += "?cursor=" + url.QueryEscape(cursor)
	}
	client, err := authenticatedClient()
	if err != nil {
		return err
	}
	var result any
	if err := client.get(ctx, endpoint, &result); err != nil {
		return err
	}
	return writeOK(map[string]any{key: result})
}

func parseSpaceIDArgs(args []string, command string) (string, error) {
	spaceID := ""
	provided := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--space-id":
			if provided {
				return "", usageError("--space-id may only be provided once")
			}
			value, next, err := requiredOptionValue(args, i)
			if err != nil {
				return "", err
			}
			spaceID = strings.TrimSpace(value)
			provided = true
			i = next
		default:
			return "", usageError(fmt.Sprintf("unknown spaces %s option %q", command, args[i]))
		}
	}
	if err := validateSpaceUUID("--space-id", spaceID); err != nil {
		return "", err
	}
	return spaceID, nil
}

func validateSpaceUUID(option, value string) error {
	if value == "" {
		return usageError(option + " is required")
	}
	if !uuidPattern.MatchString(value) {
		return usageError(option + " must be a UUID")
	}
	return nil
}

func spacesListRequest(ctx context.Context, client *APIClient) (any, error) {
	var result any
	if err := client.get(ctx, "/spaces/", &result); err != nil {
		return nil, err
	}
	return result, nil
}

func spaceGetRequest(ctx context.Context, client *APIClient, spaceID string) (any, error) {
	var result any
	if err := client.get(ctx, fmt.Sprintf("/spaces/%s/", spaceID), &result); err != nil {
		return nil, err
	}
	return result, nil
}

func spacePostsListRequest(ctx context.Context, client *APIClient, opts *spacePostsListOptions) (any, error) {
	var result any
	if err := client.get(ctx, opts.endpoint(), &result); err != nil {
		return nil, err
	}
	return result, nil
}
