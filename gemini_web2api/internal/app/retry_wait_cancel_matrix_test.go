package app

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type retryWaitCase struct {
	name      string
	setupReq  func(reqs *atomic.Int32) func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error)
	wantStage string
}

func runGeminiRetryWaitCancel(t *testing.T, tc retryWaitCase) {
	t.Helper()
	acctID, restore := setupP12(t, 3, 2)
	defer restore()
	rtMu.Lock()
	oldTimeout := rtVal.RetryOnTimeout
	rtVal.RetryOnTimeout = true
	rtMu.Unlock()
	defer func() { rtMu.Lock(); rtVal.RetryOnTimeout = oldTimeout; rtMu.Unlock() }()

	var reqs atomic.Int32
	doGeminiRequest = tc.setupReq(&reqs)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	done := make(chan error, 1)
	go func() {
		_, err := streamGenerateOnce(ctx, "hi", "hi", p12Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for reqs.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if reqs.Load() < 1 {
		t.Fatalf("%s: upstream request never started", tc.name)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: err=%v want context.Canceled", tc.name, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: did not return promptly after cancel", tc.name)
	}

	time.Sleep(200 * time.Millisecond)
	if got := reqs.Load(); got != 1 {
		t.Fatalf("%s: upstream requests=%d want=1 (no subsequent attempt)", tc.name, got)
	}
	m := tr.SnapshotMap()
	if got := m["upstream_attempts"].(int); got != 1 {
		t.Fatalf("%s: upstream_attempts=%d want=1 trace=%v", tc.name, got, m)
	}
	if got := m["retry_count"].(int); got != 1 {
		t.Fatalf("%s: retry_count=%d want=1 (finished attempt only) trace=%v", tc.name, got, m)
	}
	if stage, _ := m["request_cancel_stage"].(string); stage != tc.wantStage {
		t.Fatalf("%s: request_cancel_stage=%q want=%q trace=%v", tc.name, stage, tc.wantStage, m)
	}
}

func TestRetryWaitCancel_Gemini_UpstreamError(t *testing.T) {
	runGeminiRetryWaitCancel(t, retryWaitCase{
		name: "gemini_upstream_error",
		setupReq: func(reqs *atomic.Int32) func(context.Context, string, string, map[string]string, string, func(string) error) (int, []byte, int64, []string, error) {
			return func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
				reqs.Add(1)
				return 0, nil, 0, nil, errors.New("boom")
			}
		},
		wantStage: "retry_wait",
	})
}

func TestRetryWaitCancel_Gemini_Status500(t *testing.T) {
	runGeminiRetryWaitCancel(t, retryWaitCase{
		name: "gemini_status_500",
		setupReq: func(reqs *atomic.Int32) func(context.Context, string, string, map[string]string, string, func(string) error) (int, []byte, int64, []string, error) {
			return func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
				reqs.Add(1)
				return 500, []byte("err"), 5, nil, nil
			}
		},
		wantStage: "retry_wait",
	})
}

func TestRetryWaitCancel_Gemini_EmptyFrame(t *testing.T) {
	runGeminiRetryWaitCancel(t, retryWaitCase{
		name: "gemini_empty_frame",
		setupReq: func(reqs *atomic.Int32) func(context.Context, string, string, map[string]string, string, func(string) error) (int, []byte, int64, []string, error) {
			return func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
				reqs.Add(1)
				return 200, []byte(p12EmptyRaw()), 5, nil, nil
			}
		},
		wantStage: "retry_wait",
	})
}

func TestRetryWaitCancel_Gemini_FailureReply(t *testing.T) {
	failure := p12FailureRaw()
	if !hasFailureReply(failure) {
		t.Skip("synthetic failure fixture not recognized")
	}
	runGeminiRetryWaitCancel(t, retryWaitCase{
		name: "gemini_failure_reply",
		setupReq: func(reqs *atomic.Int32) func(context.Context, string, string, map[string]string, string, func(string) error) (int, []byte, int64, []string, error) {
			return func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
				reqs.Add(1)
				return 200, []byte(failure), 5, nil, nil
			}
		},
		wantStage: "retry_wait",
	})
}

func runConvRetryWaitCancel(t *testing.T, name string, status int, raw []byte, reqErr error) {
	t.Helper()
	acctID, restore := setupP12(t, 3, 2)
	defer restore()
	rtMu.Lock()
	oldTimeout := rtVal.RetryOnTimeout
	rtVal.RetryOnTimeout = true
	rtMu.Unlock()
	defer func() { rtMu.Lock(); rtVal.RetryOnTimeout = oldTimeout; rtMu.Unlock() }()

	var reqs atomic.Int32
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		reqs.Add(1)
		return status, raw, 5, nil, reqErr
	}
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	conv := &convState{cookie: "__Secure-1PSID=test", isLogin: false}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	done := make(chan error, 1)
	go func() {
		_, err := streamGenerateConv(ctx, "hi", p12Model(acctID), conv, nil, nil, tr)
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for reqs.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if reqs.Load() < 1 {
		t.Fatalf("%s: upstream request never started", name)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: err=%v want context.Canceled", name, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: did not return promptly after cancel", name)
	}
	time.Sleep(200 * time.Millisecond)
	if got := reqs.Load(); got != 1 {
		t.Fatalf("%s: upstream requests=%d want=1 (no subsequent attempt)", name, got)
	}
	m := tr.SnapshotMap()
	if stage, _ := m["request_cancel_stage"].(string); stage != "retry_wait" {
		t.Fatalf("%s: request_cancel_stage=%q want=retry_wait trace=%v", name, stage, m)
	}
	// streamGenerateConv currently does not emit BeginAttempt/FinishAttempt trace events.
	// The key invariants here are: no subsequent upstream request and prompt cancellation.
	if got, ok := m["upstream_attempts"].(int); ok && got > 1 {
		t.Fatalf("%s: upstream_attempts=%d want <=1 trace=%v", name, got, m)
	}
	if got, ok := m["retry_count"].(int); ok && got > 0 {
		t.Fatalf("%s: retry_count=%d want 0 (no attempt lifecycle tracked/started) trace=%v", name, got, m)
	}
}

func TestRetryWaitCancel_Conv_UpstreamError(t *testing.T) {
	runConvRetryWaitCancel(t, "conv_upstream_error", 0, nil, errors.New("boom"))
}

func TestRetryWaitCancel_Conv_FailureReply(t *testing.T) {
	failure := p12FailureRaw()
	if !hasFailureReply(failure) {
		t.Skip("synthetic failure fixture not recognized")
	}
	runConvRetryWaitCancel(t, "conv_failure_reply", 200, []byte(failure), nil)
}

func TestRetryWaitCancel_WebChannel_PromptGap(t *testing.T) {
	restore := p15SetupWCKey(t)
	defer restore()
	downlinkReady := make(chan struct{}, 1)
	srv := p15WCServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		// [[[]]] is classified as Ack by wcClassify; sendPrompt() then waits wcPromptGap (500ms).
		_, _ = w.Write([]byte("6\n[[[]]]"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case downlinkReady <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}, nil)
	defer srv.Close()
	wcEndpoint = srv.URL

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, _, _, err := doWebChannelRequest(ctx, wcRequest{HexID: "h", Mode: 1, Prompt: "hi"}, "", nil)
		done <- err
	}()
	select {
	case <-downlinkReady:
	case <-time.After(3 * time.Second):
		t.Fatal("downlink not established")
	}
	// Ack triggers sendPrompt(); cancel during wcPromptGap (500ms).
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("webchannel prompt gap cancel did not return promptly")
	}
}
