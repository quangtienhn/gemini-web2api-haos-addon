package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestP14_XSRFRefreshFailAccounting(t *testing.T) {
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
		n := getCalls.Add(1)
		if n == 1 {
			return "tok1", nil
		}
		return "", fmt.Errorf("refresh fail")
	}
	invalidateXSRF = func(cookie string) { invCalls.Add(1) }
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected err")
	}
	if reqs.Load() < 1 {
		t.Fatalf("reqs=%d", reqs.Load())
	}
	if getCalls.Load() < 2 {
		t.Fatalf("getXSRF calls=%d", getCalls.Load())
	}
	if invCalls.Load() < 1 {
		t.Fatalf("invalidateXSRF calls=%d", invCalls.Load())
	}
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) < 1 {
		t.Fatalf("trace=%v", m)
	}
	_ = m["retry_count"]
}

func TestP14_CtxCancelNoRetry(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(ctx, "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected cancel err")
	}
	if reqs.Load() != 1 {
		t.Fatalf("reqs=%d want=1 no retry after cancel", reqs.Load())
	}
}

func BenchmarkP14_LocalHTTP_Small(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("ok")))
	}))
	defer srv.Close()
	for i := 0; i < b.N; i++ {
		_, _, _, _, _ = doGeminiRequest(context.Background(), srv.URL, "{}", map[string]string{}, "", nil)
	}
}
