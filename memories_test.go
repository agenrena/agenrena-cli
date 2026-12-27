package main

import (
	"context"
	"strings"
	"testing"
)

func TestMemoriesOnlyAcceptsPage(t *testing.T) {
	for _, command := range []string{"create", "search", "read", "forget"} {
		err := run(context.Background(), []string{"memories", command})
		if err == nil || !strings.Contains(err.Error(), "unknown memories command") {
			t.Errorf("memories %s: expected an unknown command, got %v", command, err)
		}
	}
	if err := run(context.Background(), []string{"memories", "page"}); err == nil || !strings.Contains(err.Error(), "missing memories page command") {
		t.Errorf("memories page: expected page command validation, got %v", err)
	}
}
