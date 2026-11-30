package app

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestP17_P0A_HandlerToRealUpstream_Cancel(t *testing.T) {
	for i := 0; i < 5; i++ {
		t.Run(fmtIter(i), func(t *testing.T) {
			acctID, restore := p13Setup(t, 1, 0)
			defer restore()
			setupTraceHandlerTest(t)
			var upstreamReqs atomic.Int32
			upstreamStarted := make(chan struct{}, 1)
			upstreamCanceled := make(chan struct{}, 1)
			// Server B: fake upstream, real HTTP transport target
			srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamReqs.Add(1)
				select {
				case upstreamStarted <- struct{}{}:
				default:
				}
				w.WriteHeader(200)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				<-r.Context().Done()
				select {
				case upstreamCanceled <- struct{}{}:
				default:
				}
			}))
			defer srvB.Close()

			orig := doGeminiRequest
			doGeminiRequest = p13RealTransportWrapper(orig, srvB.URL)
			getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
				return "tok", nil
			}
			invalidateXSRF = func(cookie string) {}

			// Server A: real app handler
			srvA := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
			defer srvA.Close()

			ctx, cancel := context.WithCancel(context.Background())
			body := `{"model":"gemini-3.6-flash","messages":[{"role":"user","content":"hello"}],"stream":true}`
			req, _ := http.NewRequestWithContext(ctx, "POST", srvA.URL+"/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("client do: %v", err)
			}
			defer resp.Body.Close()

			select {
			case <-upstreamStarted:
			case <-time.After(5 * time.Second):
				t.Fatalf("upstream did not receive request")
			}
			cancel()
			// drain client response
			io.Copy(io.Discard, bufio.NewReader(resp.Body))
			resp.Body.Close()

			select {
			case <-upstreamCanceled:
			case <-time.After(5 * time.Second):
				t.Fatalf("upstream context not canceled")
			}
			time.Sleep(200 * time.Millisecond)
			if upstreamReqs.Load() != 1 {
				t.Fatalf("upstreamReqs=%d want=1 no retry", upstreamReqs.Load())
			}
			_ = acctID
		})
	}
}

func fmtIter(i int) string { return "iter_" + string(rune('0'+i)) }

func TestP17_P0B_PartialThenEmpty_NoRetry(t *testing.T) {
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
		// end response with no more content - effectively empty after partial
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
		t.Fatalf("reqs=%d want=1 no retry after partial+empty", reqs.Load())
	}
	if tr.SnapshotMap()["retry_count"].(int) != 0 {
		t.Fatalf("retry=%v", tr.SnapshotMap()["retry_count"])
	}
	if len(deltas) == 0 {
		t.Fatalf("expected partial emitted")
	}
}

func TestP17_P0B_PartialThenMalformed_NoRetry(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("partial")))
		w.Write([]byte("\n{bad json\n"))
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
		t.Fatalf("reqs=%d want=1 no retry after partial+malformed", reqs.Load())
	}
	if tr.SnapshotMap()["retry_count"].(int) != 0 {
		t.Fatalf("retry=%v", tr.SnapshotMap()["retry_count"])
	}
	if len(deltas) == 0 {
		t.Fatalf("expected partial emitted")
	}
}

func TestP17_P0B_PartialThenUpstream500_NoRetry(t *testing.T) {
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
		// simulate mid-stream failure by closing abruptly; transport error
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
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, _ = streamGenerateOnce(context.Background(), "hi", "hi", p13Model(acctID), nil, func(string) {}, nil, map[int64]bool{}, tr)
	if reqs.Load() != 1 {
		t.Fatalf("reqs=%d want=1", reqs.Load())
	}
	if tr.SnapshotMap()["retry_count"].(int) != 0 {
		t.Fatalf("retry=%v", tr.SnapshotMap()["retry_count"])
	}
}

func TestP17_P0B_HandlerDisconnectAfterPartial_RealTransport(t *testing.T) {
	acctID, restore := p13Setup(t, 1, 0)
	defer restore()
	setupTraceHandlerTest(t)
	var upstreamReqs atomic.Int32
	upstreamStarted := make(chan struct{}, 1)
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		select {
		case upstreamStarted <- struct{}{}:
		default:
		}
		w.WriteHeader(200)
		w.Write([]byte(p12ContentRaw("partial")))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srvB.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srvB.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	srvA := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer srvA.Close()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srvA.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gemini-3.6-flash","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	got := false
	for {
		line, e := reader.ReadString('\n')
		if strings.Contains(line, "partial") {
			got = true
			break
		}
		if e != nil {
			break
		}
	}
	if !got {
		t.Fatalf("no partial observed")
	}
	cancel()
	io.Copy(io.Discard, reader)
	time.Sleep(300 * time.Millisecond)
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstreamReqs=%d want=1", upstreamReqs.Load())
	}
	_ = acctID
}
