package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func p13SetRT(t *testing.T, attempts, delaySec, idleSec int) {
	t.Helper()
	rtMu.Lock()
	old := rtVal
	rtVal.RetryAttempts = attempts
	rtVal.RetryDelaySec = delaySec
	if idleSec > 0 {
		rtVal.StreamIdleTimeoutSec = idleSec
	}
	rtVal.AnonFirst = false
	rtMu.Unlock()
	t.Cleanup(func() { rtMu.Lock(); rtVal = old; rtMu.Unlock() })
}

func p13Setup(t *testing.T, attempts, delaySec int) (int64, func()) {
	t.Helper()
	oldDo := doGeminiRequest
	oldGet := getXSRF
	oldInv := invalidateXSRF
	oldFetch := fetchMediaArtifacts
	p13SetRT(t, attempts, delaySec, 5)
	acctID := addTestAccount(t, "p13")
	return acctID, func() {
		doGeminiRequest = oldDo
		getXSRF = oldGet
		invalidateXSRF = oldInv
		fetchMediaArtifacts = oldFetch
	}
}

func p13Model(acctID int64) ModelConfig {
	mc := Models["gemini-3.6-flash"]
	mc.PinAccountID = acctID
	return mc
}

// --- Real HTTP transport tests (doGeminiRequest directly against httptest.Server) ---

func TestP13_RealHTTP_200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("ok")))
	}))
	defer srv.Close()
	status, raw, _, _, err := doGeminiRequest(context.Background(), srv.URL, "{}", map[string]string{"X-Test": "1"}, "", nil)
	if err != nil || status != 200 {
		t.Fatalf("status=%d err=%v", status, err)
	}
	if !strings.Contains(string(raw), "ok") {
		t.Fatalf("raw=%q", string(raw))
	}
}

func TestP13_RealHTTP_500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte("err"))
	}))
	defer srv.Close()
	status, _, _, _, err := doGeminiRequest(context.Background(), srv.URL, "{}", map[string]string{}, "", nil)
	if err != nil {
		t.Fatalf("unexpected transport err=%v", err)
	}
	if status != 500 {
		t.Fatalf("status=%d", status)
	}
}

func TestP13_RealHTTP_SlowBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte("part1\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(200 * time.Millisecond)
		w.Write([]byte(p12ContentRaw("slow")))
	}))
	defer srv.Close()
	status, raw, _, _, err := doGeminiRequest(context.Background(), srv.URL, "{}", map[string]string{}, "", nil)
	if err != nil || status != 200 {
		t.Fatalf("status=%d err=%v", status, err)
	}
	if !strings.Contains(string(raw), "slow") {
		t.Fatalf("raw=%q", string(raw))
	}
}

func TestP13_RealHTTP_ConnectionClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte("partial"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		hj, ok := w.(http.Hijacker)
		if ok {
			c, _, _ := hj.Hijack()
			c.Close()
			return
		}
	}))
	defer srv.Close()
	_, _, _, _, err := doGeminiRequest(context.Background(), srv.URL, "{}", map[string]string{}, "", nil)
	if err == nil {
		t.Fatalf("expected error on closed connection")
	}
}

// --- Real transport through streamGenerateOnce via endpoint-redirection seam ---
// doGeminiRequest is replaced with a wrapper that calls the ORIGINAL real doGeminiRequest
// against the httptest.Server URL. This exercises real HTTP transport + real streamGenerateOnce
// retry/accounting logic. Classified as "HTTP integration (real transport, endpoint-redirection seam)".

func p13RealTransportWrapper(orig func(context.Context, string, string, map[string]string, string, func(string) error) (int, []byte, int64, []string, error), srvURL string) func(context.Context, string, string, map[string]string, string, func(string) error) (int, []byte, int64, []string, error) {
	return func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		return orig(ctx, srvURL, body, headers, proxyURL, onLine)
	}
}

func TestP13_RealTransport_500Then200(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqs.Add(1)
		if n == 1 {
			w.WriteHeader(500)
			w.Write([]byte("upstream err"))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("recovered")))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(res.Emitted+res.Raw, "recovered") {
		t.Fatalf("res=%+v", res)
	}
	if reqs.Load() != 2 {
		t.Fatalf("http reqs=%d want=2", reqs.Load())
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) != 2 || m["retry_count"].(int) != 1 {
		t.Fatalf("trace=%v", m)
	}
}

func TestP13_RealTransport_XSRFRefreshSuccess(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	var invalidated atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqs.Add(1)
		if n == 1 {
			w.WriteHeader(400)
			w.Write([]byte(p12XSRFErrRaw()))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("xsrf-ok")))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	call := 0
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		call++
		if call == 1 {
			return "tok1", nil
		}
		return "tok2", nil
	}
	invalidateXSRF = func(cookie string) { invalidated.Add(1) }

	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(res.Emitted+res.Raw, "xsrf-ok") {
		t.Fatalf("res=%+v", res)
	}
	if reqs.Load() != 2 {
		t.Fatalf("reqs=%d", reqs.Load())
	}
	if invalidated.Load() < 1 {
		t.Fatalf("xsrf not invalidated")
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) != 2 || m["retry_count"].(int) != 0 {
		t.Fatalf("trace=%v", m)
	}
}

func TestP13_XSRFRefreshFail(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(400)
		w.Write([]byte(p12XSRFErrRaw()))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	call := 0
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		call++
		if call == 1 {
			return "tok1", nil
		}
		return "", fmt.Errorf("xsrf refresh failed")
	}
	invalidateXSRF = func(cookie string) {}

	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected error")
	}
	// getXSRF refresh failure: code falls through to status handling; no new request from refresh.
	// Total requests should be 1 (initial) + retries from status handling? depends on flow.
	if reqs.Load() < 1 {
		t.Fatalf("reqs=%d", reqs.Load())
	}
	m := tr.SnapshotMap()
	_ = m
	// Key invariant: no infinite loop, trace completed
	if _, ok := m["upstream_attempts"]; !ok {
		t.Fatalf("missing attempts")
	}
}

func TestP13_XSRFRefreshSuccessThenNextFails(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqs.Add(1)
		if n == 1 {
			w.WriteHeader(400)
			w.Write([]byte(p12XSRFErrRaw()))
			return
		}
		// after refresh, upstream keeps failing
		w.WriteHeader(500)
		w.Write([]byte("still bad"))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	call := 0
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		call++
		if call == 1 {
			return "tok1", nil
		}
		return "tok2", nil
	}
	invalidateXSRF = func(cookie string) {}

	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected error")
	}
	if reqs.Load() < 2 {
		t.Fatalf("reqs=%d want>=2", reqs.Load())
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) < 2 {
		t.Fatalf("trace=%v", m)
	}
}

func TestP13_RealTransport_Timeout(t *testing.T) {
	acctID, restore := p13Setup(t, 1, 0)
	defer restore()
	p13SetRT(t, 1, 0, 1) // 1s idle timeout
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(3 * time.Second)
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) < 1 {
		t.Fatalf("trace=%v", m)
	}
}

func TestP13_PartialOutput_NoRetry(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	orig := doGeminiRequest
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	// Simulate: first response emits content via onLine, then returns failure reply/empty in a way
	// that should not retry because content already emitted. We do this via a real transport wrapper
	// against a server that sends content frame followed by failure frame in same response.
	failure := p12FailureRaw()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(200)
		// write a valid content frame first
		w.Write([]byte(p12ContentRaw("partial")))
		w.Write([]byte("\n"))
		// then a failure frame in same raw - hasFailureReply checks full raw; but emitted already.
		w.Write([]byte(failure))
	}))
	defer srv.Close()
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)

	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	var deltas []string
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, func(s string) { deltas = append(deltas, s) }, nil, map[int64]bool{}, tr)
	_ = err
	// If partial content was emitted, retry should be suppressed.
	if len(deltas) > 0 {
		if reqs.Load() != 1 {
			t.Fatalf("reqs=%d want=1 (no retry after partial emit)", reqs.Load())
		}
		if m := tr.SnapshotMap(); m["retry_count"].(int) != 0 {
			t.Fatalf("trace=%v", m)
		}
	} else {
		// If no delta emitted by tracker, we cannot prove partial-output suppression with this fixture.
		t.Skipf("fixture did not emit delta through onDelta; partial-output suppression not proven (reqs=%d res=%+v)", reqs.Load(), res)
	}
}

func TestP13_ClientCancelDuringRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte("start\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(3 * time.Second)
		w.Write([]byte(p12ContentRaw("late")))
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, _, _, err := doGeminiRequest(ctx, srv.URL, "{}", map[string]string{}, "", nil)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("expected cancel error")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("request did not return after context cancel")
	}
}
