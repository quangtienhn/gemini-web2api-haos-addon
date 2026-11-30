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

func p15SetupWCKey(t *testing.T) func() {
	t.Helper()
	wcKeyMu.Lock()
	oldK, oldT := wcKey, wcKeyAt
	wcKey = "AIzaSyAaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	wcKeyAt = time.Now()
	wcKeyMu.Unlock()
	oldEP := wcEndpoint
	oldSend := wcSend
	wcSend = func(ctx context.Context, method, u, body, cookie, proxyURL string) (*wcResp, error) {
		req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(body))
		if err != nil {
			return nil, err
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		return &wcResp{status: resp.StatusCode, setCookie: resp.Header.Values("Set-Cookie"), sessionID: resp.Header.Get("X-HTTP-Session-Id"), body: resp.Body}, nil
	}
	return func() {
		wcEndpoint = oldEP
		wcSend = oldSend
		wcKeyMu.Lock()
		wcKey, wcKeyAt = oldK, oldT
		wcKeyMu.Unlock()
	}
}

// p15WCServer creates a minimal WebChannel fake. handlers can block on ctx.
func p15WCServer(t *testing.T, onHandshake, onDownlink, onPost func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method == "GET" && q.Get("RID") == "rpc" {
			if onDownlink != nil {
				onDownlink(w, r)
				return
			}
			w.WriteHeader(200)
			return
		}
		if r.Method == "POST" && q.Get("RID") != "rpc" && q.Get("SID") == "" {
			if onHandshake != nil {
				onHandshake(w, r)
				return
			}
			w.Header().Set("X-HTTP-Session-Id", "gsid1")
			w.WriteHeader(200)
			fmt.Fprint(w, "15\n[[0,[\"c\",\"sid1\",null,8]]]")
			return
		}
		if onPost != nil {
			onPost(w, r)
			return
		}
		w.WriteHeader(200)
		fmt.Fprint(w, "1\n1")
	}))
}

func TestP15_WebChannel_CancelDuringDownlink(t *testing.T) {
	restore := p15SetupWCKey(t)
	defer restore()
	var downlinkStarted atomic.Int32
	srv := p15WCServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		downlinkStarted.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// keep connection open; client should cancel
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}, nil)
	defer srv.Close()
	wcEndpoint = srv.URL
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, _, _, err := doWebChannelRequest(ctx, wcRequest{HexID: "h", Mode: 1, Prompt: "hi"}, "", nil)
		done <- err
	}()
	// wait for downlink to start
	deadline := time.Now().Add(3 * time.Second)
	for downlinkStarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("expected cancel error")
		}
		if !strings.Contains(err.Error(), "context canceled") && !strings.Contains(err.Error(), "Canceled") {
			// accept context.Canceled
			if ctx.Err() == nil {
				t.Fatalf("ctx not canceled? err=%v", err)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("doWebChannelRequest did not return after cancel")
	}
}

func TestP15_WebChannel_CancelDuringHandshake(t *testing.T) {
	restore := p15SetupWCKey(t)
	defer restore()
	started := make(chan struct{}, 1)
	srv := p15WCServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}, nil, nil)
	defer srv.Close()
	wcEndpoint = srv.URL
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, _, _, err := doWebChannelRequest(ctx, wcRequest{HexID: "h", Mode: 1, Prompt: "hi"}, "", nil)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("handshake not started")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected err")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not return")
	}
}

func TestP15_XSRFRefreshSuccess_ExactAccounting(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs, getCalls, invCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqs.Add(1)
		if n == 1 {
			w.WriteHeader(400)
			w.Write([]byte(p12XSRFErrRaw()))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("ok")))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		getCalls.Add(1)
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) { invCalls.Add(1) }
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if res == nil || !strings.Contains(res.Emitted, "ok") && !strings.Contains(res.Raw, "ok") {
		t.Fatalf("res=%+v", res)
	}
	if reqs.Load() != 2 {
		t.Fatalf("reqs=%d want=2", reqs.Load())
	}
	if getCalls.Load() < 1 {
		t.Fatalf("getXSRF=%d want>=1", getCalls.Load())
	}
	if invCalls.Load() != 1 {
		t.Fatalf("invalidate=%d want=1", invCalls.Load())
	}
	m := tr.SnapshotMap()
	// xsrf_recovery: FinishAttempt called with empty retryReason => no retry increment per current semantics
	if m["upstream_attempts"].(int) != 2 {
		t.Fatalf("attempts=%v trace=%v", m["upstream_attempts"], m)
	}
	if m["retry_count"].(int) != 0 {
		t.Fatalf("retry_count=%v trace=%v", m["retry_count"], m)
	}
}

func TestP15_XSRFRefreshFail_ExactAccounting(t *testing.T) {
	acctID, restore := p13Setup(t, 1, 0)
	defer restore()
	var reqs, getCalls, invCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(400)
		w.Write([]byte(p12XSRFErrRaw()))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		n := getCalls.Add(1)
		if n == 1 {
			return "tok1", nil
		} // initial
		return "", fmt.Errorf("refresh fail")
	}
	invalidateXSRF = func(cookie string) { invCalls.Add(1) }
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected err")
	}
	if reqs.Load() != 1 {
		t.Fatalf("reqs=%d want=1 (refresh fail falls through to normal 400 handling; RetryAttempts=1)", reqs.Load())
	}
	if invCalls.Load() != 1 {
		t.Fatalf("invalidate=%d want=1", invCalls.Load())
	}
	if getCalls.Load() < 2 {
		t.Fatalf("getXSRF=%d want>=2", getCalls.Load())
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) != 1 {
		t.Fatalf("attempts=%v trace=%v", m["upstream_attempts"], m)
	}
	// Falls through to normal status!=200 handling; with RetryAttempts=1 no retry
	if m["retry_count"].(int) != 0 {
		t.Fatalf("retry_count=%v trace=%v", m["retry_count"], m)
	}
}

func TestP15_XSRFRefreshSuccessThenNextFails_Exact(t *testing.T) {
	acctID, restore := p13Setup(t, 2, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqs.Add(1)
		if n == 1 {
			w.WriteHeader(400)
			w.Write([]byte(p12XSRFErrRaw()))
			return
		}
		w.WriteHeader(500)
		w.Write([]byte("upstream err"))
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
		t.Fatalf("expected err")
	}
	if reqs.Load() != 3 {
		t.Fatalf("reqs=%d want=3 (xsrf recovery + 500 + retry 500)", reqs.Load())
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) != 3 {
		t.Fatalf("attempts=%v trace=%v", m["upstream_attempts"], m)
	}
	// xsrf_recovery has empty retryReason (no increment), then 500 retries once (retry_count 1) then final 500 no retry increment? depends
	// Actual: attempt1=400 xsrf recovery (no retry), attempt2=500 retry (count 1), attempt3=500 final (no retry) => retry_count==1
	if m["retry_count"].(int) != 1 {
		t.Fatalf("retry_count=%v trace=%v", m["retry_count"], m)
	}
}

func TestP15_MalformedBody_NoPanic(t *testing.T) {
	acctID, restore := p13Setup(t, 1, 0)
	defer restore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte("not json at all {{{"))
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
		t.Fatalf("expected err")
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) < 1 {
		t.Fatalf("trace=%v", m)
	}
}

func TestP15_EmptyBody_NoPanic(t *testing.T) {
	acctID, restore := p13Setup(t, 1, 0)
	defer restore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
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
		t.Fatalf("expected err")
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) < 1 {
		t.Fatalf("trace=%v", m)
	}
}

func TestP15_PartialOutputThenClose_NoRetry(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("partial")))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// abrupt close
		hj, ok := w.(http.Hijacker)
		if ok {
			c, _, _ := hj.Hijack()
			c.Close()
			return
		}
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	var deltas []string
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, _ = streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, func(d string) { deltas = append(deltas, d) }, nil, map[int64]bool{}, tr)
	if reqs.Load() != 1 {
		t.Fatalf("reqs=%d want=1 no retry after partial", reqs.Load())
	}
	m := tr.SnapshotMap()
	if m["retry_count"].(int) != 0 {
		t.Fatalf("retry=%v trace=%v", m["retry_count"], m)
	}
	if len(deltas) == 0 {
		t.Fatalf("expected partial deltas emitted")
	}
}

func TestP15_PartialOutputThenTimeout_NoRetry(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("partial")))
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
	// set short idle timeout
	rtMu.Lock()
	old := rtVal.StreamIdleTimeoutSec
	rtVal.StreamIdleTimeoutSec = 1
	rtMu.Unlock()
	defer func() { rtMu.Lock(); rtVal.StreamIdleTimeoutSec = old; rtMu.Unlock() }()
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, _ = streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, func(string) {}, nil, map[int64]bool{}, tr)
	if reqs.Load() != 1 {
		t.Fatalf("reqs=%d want=1 no retry after partial+timeout", reqs.Load())
	}
	m := tr.SnapshotMap()
	if m["retry_count"].(int) != 0 {
		t.Fatalf("retry=%v trace=%v", m["retry_count"], m)
	}
}

func TestP15_XSRFAlreadyRetried_NoSecondRefresh(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs, getCalls, invCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(400)
		w.Write([]byte(p12XSRFErrRaw()))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		getCalls.Add(1)
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) { invCalls.Add(1) }
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected err")
	}
	// First 400 triggers refresh (xsrfRetried becomes true), retry same attempt with new token gets 400 again -> should NOT refresh again
	if invCalls.Load() != 1 {
		t.Fatalf("invalidate=%d want=1 (no second refresh)", invCalls.Load())
	}
	// getCalls: 1 initial from setup? plus 1 refresh = >=2 but refresh only once
	// reqs should be 2: initial 400, after refresh another 400, then normal retry handling may apply depending on RetryAttempts
	if invCalls.Load() > 1 {
		t.Fatalf("second refresh happened")
	}
	_ = reqs.Load()
}
