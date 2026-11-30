package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func setupWCKeyTest(t *testing.T) {
	t.Helper()
	wcKeyMu.Lock()
	oldK, oldAt := wcKey, wcKeyAt
	wcKey, wcKeyAt = "", time.Time{}
	wcKeyMu.Unlock()
	oldFetch := fetchAppPage
	t.Cleanup(func() {
		fetchAppPage = oldFetch
		wcKeyMu.Lock()
		wcKey, wcKeyAt = oldK, oldAt
		wcKeyMu.Unlock()
	})
}

func TestWebChannelBootstrap_ColdCache_CallerCancel(t *testing.T) {
	setupWCKeyTest(t)
	started := make(chan struct{}, 1)
	fetchAppPage = func(ctx context.Context, cookie string, authuser int, proxyURL string) ([]byte, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := webChannelAPIKey(ctx, "")
		errCh <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("fetchAppPage not started")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("webChannelAPIKey did not return after caller cancel")
	}
	wcKeyMu.Lock()
	gotK, gotAt := wcKey, wcKeyAt
	wcKeyMu.Unlock()
	if gotK != "" || !gotAt.IsZero() {
		t.Fatalf("cache published on cancel: key=%q at=%v", gotK, gotAt)
	}
}

func TestWebChannelBootstrap_ExpiredCache_CallerCancelDuringRefresh(t *testing.T) {
	setupWCKeyTest(t)
	wcKeyMu.Lock()
	wcKey = "OLD_AIzaSyAaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	wcKeyAt = time.Now().Add(-wcKeyTTL - time.Minute)
	wcKeyMu.Unlock()

	started := make(chan struct{}, 1)
	fetchAppPage = func(ctx context.Context, cookie string, authuser int, proxyURL string) ([]byte, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := webChannelAPIKey(ctx, "")
		errCh <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh fetch not started")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("webChannelAPIKey did not return after caller cancel")
	}
	wcKeyMu.Lock()
	gotK := wcKey
	wcKeyMu.Unlock()
	if gotK != "OLD_AIzaSyAaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("stale/partial cache published on cancel: %q", gotK)
	}
}

func TestWebChannelBootstrap_CacheHit_NoFetch(t *testing.T) {
	setupWCKeyTest(t)
	wcKeyMu.Lock()
	wcKey = "AIzaSyAaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	wcKeyAt = time.Now()
	wcKeyMu.Unlock()
	var calls atomic.Int32
	fetchAppPage = func(ctx context.Context, cookie string, authuser int, proxyURL string) ([]byte, error) {
		calls.Add(1)
		return nil, errors.New("should not fetch")
	}
	k, err := webChannelAPIKey(context.Background(), "")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if k != "AIzaSyAaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("key=%q", k)
	}
	if calls.Load() != 0 {
		t.Fatalf("fetch calls=%d want=0", calls.Load())
	}
}

func TestWebChannelBootstrap_NormalSuccess(t *testing.T) {
	setupWCKeyTest(t)
	var calls atomic.Int32
	fetchAppPage = func(ctx context.Context, cookie string, authuser int, proxyURL string) ([]byte, error) {
		calls.Add(1)
		return []byte(`prefix "d2zJAe":"AIzaSy123456789012345678901234567890123" suffix`), nil
	}
	k, err := webChannelAPIKey(context.Background(), "")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if k != "AIzaSy123456789012345678901234567890123" {
		t.Fatalf("key=%q", k)
	}
	if calls.Load() != 1 {
		t.Fatalf("fetch calls=%d want=1", calls.Load())
	}
	wcKeyMu.Lock()
	gotK := wcKey
	gotAt := wcKeyAt
	wcKeyMu.Unlock()
	if gotK != k || gotAt.IsZero() {
		t.Fatalf("cache not published: key=%q at=%v", gotK, gotAt)
	}
	// second call should reuse cache
	k2, err := webChannelAPIKey(context.Background(), "")
	if err != nil || k2 != k {
		t.Fatalf("reuse err=%v key=%q", err, k2)
	}
	if calls.Load() != 1 {
		t.Fatalf("fetch calls after reuse=%d want=1", calls.Load())
	}
}
func TestWebChannelBootstrap_ColdCache_InternalTimeout(t *testing.T) {
	setupWCKeyTest(t)
	fetchAppPage = func(ctx context.Context, cookie string, authuser int, proxyURL string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := webChannelAPIKey(ctx, "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	wcKeyMu.Lock()
	gotK := wcKey
	wcKeyMu.Unlock()
	if gotK != "" {
		t.Fatalf("cache published on timeout: %q", gotK)
	}
}
