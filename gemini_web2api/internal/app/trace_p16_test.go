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

func TestP16_HandlerDisconnect_NoRetry(t *testing.T) {
	setupTraceHandlerTest(t)
	var calls atomic.Int32
	upstreamCanceled := make(chan struct{}, 1)
	ch := captureTraceCallGemini(t, func(ctx context.Context, prompt, latest string, mc ModelConfig, tools []map[string]interface{}, images []pendingUpload, onDelta, onReasoning func(string), trace *RequestTrace) (string, []ToolCall, *StreamResult, error) {
		calls.Add(1)
		trace.MarkUpstreamRequestStart()
		if onDelta != nil {
			onDelta("partial")
		}
		select {
		case <-ctx.Done():
			select {
			case upstreamCanceled <- struct{}{}:
			default:
			}
			trace.FinishAttempt(0, "context_canceled", "", 0)
			return "", nil, &StreamResult{}, ctx.Err()
		case <-time.After(5 * time.Second):
			return "done", nil, &StreamResult{}, nil
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/v1/chat/completions", strings.NewReader(chatReqBody("gemini-3.6-flash", true, false)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	gotPartial := false
	for {
		line, err := reader.ReadString('\n')
		if strings.Contains(line, "partial") {
			gotPartial = true
			break
		}
		if err != nil {
			break
		}
	}
	cancel()
	io.Copy(io.Discard, resp.Body)
	select {
	case <-upstreamCanceled:
	case <-time.After(3 * time.Second):
		t.Fatalf("upstream ctx not canceled")
	}
	time.Sleep(200 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("calls=%d want=1 no retry", calls.Load())
	}
	if !gotPartial {
		t.Fatalf("did not observe partial stream")
	}
	tr := waitTrace(t, ch)
	m := tr.SnapshotMap()
	if m["retry_count"].(int) != 0 {
		t.Fatalf("retry=%v trace=%v", m["retry_count"], m)
	}
}

func TestP16_WebChannel_CancelDuringReconnectWait(t *testing.T) {
	restore := p15SetupWCKey(t)
	defer restore()
	var getCount atomic.Int32
	srv := p15WCServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		n := getCount.Add(1)
		if n == 1 {
			// first downlink closes without end, triggering reconnect
			w.WriteHeader(200)
			w.Write([]byte("11\n[[1,[\"noop\"]]]"))
			return
		}
		// second downlink hangs
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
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
	deadline := time.Now().Add(3 * time.Second)
	for getCount.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancel err")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not return after cancel")
	}
}

func TestP16_XSRF_CancelDuringRefresh(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	refreshStarted := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.WriteHeader(400)
		w.Write([]byte(p12XSRFErrRaw()))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	var getCalls atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		if getCalls.Add(1) == 1 {
			return "tok1", nil
		}
		select {
		case refreshStarted <- struct{}{}:
		default:
		}
		cancel()
		return "", ctx.Err()
	}
	invalidateXSRF = func(cookie string) {}
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(ctx, "hi", "hi", p13Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatal("expected err")
	}
	if reqs.Load() != 1 {
		t.Fatalf("reqs=%d want=1", reqs.Load())
	}
	m := tr.SnapshotMap()
	if m["retry_count"].(int) != 0 {
		t.Fatalf("retry=%v trace=%v", m["retry_count"], m)
	}
}
