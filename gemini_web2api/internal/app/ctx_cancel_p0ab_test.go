package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWebChannelAPIKey_CallerCancel(t *testing.T) {
	wcKeyMu.Lock()
	oldKey, oldAt := wcKey, wcKeyAt
	wcKey, wcKeyAt = "", time.Time{}
	wcKeyMu.Unlock()
	t.Cleanup(func() {
		wcKeyMu.Lock()
		wcKey, wcKeyAt = oldKey, oldAt
		wcKeyMu.Unlock()
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := webChannelAPIKey(ctx, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
