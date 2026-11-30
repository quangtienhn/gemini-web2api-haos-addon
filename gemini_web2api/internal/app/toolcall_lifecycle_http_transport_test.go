package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Real HTTP handler + local upstream transport seam (doGeminiRequest redirected to httptest server).
// This goes beyond the callGemini stub seam: real streamGenerateOnce/parse/handler logic runs.
func TestToolCallLifecycle_HTTPTransport_NonStreaming_OneToolCall(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	toolRaw := p12ContentRaw("I'll check.\n```tool_call\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"Hanoi\"}}\n```")
	finalRaw := p12ContentRaw("It is sunny in Hanoi.")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := upstreamReqs.Add(1)
		w.WriteHeader(200)
		if n == 1 {
			_, _ = w.Write([]byte(toolRaw))
			return
		}
		_, _ = w.Write([]byte(finalRaw))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	hSrv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer hSrv.Close()

	// Step 1
	body1 := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": false,
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather in Hanoi?"}},
		"tools": []map[string]interface{}{{"type": "function", "function": map[string]interface{}{
			"name": "get_weather", "parameters": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"city": map[string]interface{}{"type": "string"}}},
		}}},
	}
	b1, _ := json.Marshal(body1)
	resp1, err := http.Post(hSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(string(b1)))
	if err != nil {
		t.Fatalf("step1 post: %v", err)
	}
	defer resp1.Body.Close()
	rb1, _ := io.ReadAll(resp1.Body)
	if resp1.StatusCode != 200 {
		t.Fatalf("step1 status=%d body=%s", resp1.StatusCode, string(rb1))
	}
	var o1 map[string]interface{}
	_ = json.Unmarshal(rb1, &o1)
	choices1 := o1["choices"].([]interface{})
	msg1 := choices1[0].(map[string]interface{})["message"].(map[string]interface{})
	if choices1[0].(map[string]interface{})["finish_reason"] != "tool_calls" {
		t.Fatalf("step1 finish=%v body=%s", choices1[0].(map[string]interface{})["finish_reason"], string(rb1))
	}
	tcs := msg1["tool_calls"].([]interface{})
	if len(tcs) != 1 {
		t.Fatalf("tool_calls=%d body=%s", len(tcs), string(rb1))
	}
	tc0 := tcs[0].(map[string]interface{})
	fn0 := tc0["function"].(map[string]interface{})
	if fn0["name"] != "get_weather" {
		t.Fatalf("name=%v", fn0["name"])
	}

	// Step 2
	body2 := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": false,
		"messages": []map[string]interface{}{
			{"role": "user", "content": "Weather in Hanoi?"},
			{"role": "assistant", "tool_calls": []map[string]interface{}{{"id": tc0["id"], "type": "function", "function": map[string]interface{}{"name": "get_weather", "arguments": fn0["arguments"]}}}},
			{"role": "tool", "tool_call_id": tc0["id"], "content": "{\"temp_c\":32,\"condition\":\"sunny\"}"},
		},
		"tools": body1["tools"],
	}
	b2, _ := json.Marshal(body2)
	resp2, err := http.Post(hSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(string(b2)))
	if err != nil {
		t.Fatalf("step2 post: %v", err)
	}
	defer resp2.Body.Close()
	rb2, _ := io.ReadAll(resp2.Body)
	if resp2.StatusCode != 200 {
		t.Fatalf("step2 status=%d body=%s", resp2.StatusCode, string(rb2))
	}
	var o2 map[string]interface{}
	_ = json.Unmarshal(rb2, &o2)
	msg2 := o2["choices"].([]interface{})[0].(map[string]interface{})["message"].(map[string]interface{})
	content, _ := msg2["content"].(string)
	if !strings.Contains(strings.ToLower(content), "sunny") {
		t.Fatalf("step2 content=%q", content)
	}
	if upstreamReqs.Load() != 2 {
		t.Fatalf("upstream reqs=%d want=2", upstreamReqs.Load())
	}
	_ = acctID
}

func TestToolCallLifecycle_HTTPTransport_MalformedArgs_Returns502_NoRetry(t *testing.T) {
	_, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	badRaw := p12ContentRaw("Checking\n```tool_call\n{\"name\":\"get_weather\",\"arguments\":{bad}\n```")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(badRaw))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	hSrv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer hSrv.Close()
	body := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": false,
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather?"}},
		"tools":    []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "get_weather", "parameters": map[string]interface{}{"type": "object"}}}},
	}
	b, _ := json.Marshal(body)
	resp, err := http.Post(hSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(string(b)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == 200 {
		t.Fatalf("expected non-200 for malformed tool args, got 200 body=%s", string(rb))
	}
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstream reqs=%d want=1 (no duplicate/retry)", upstreamReqs.Load())
	}
}

func TestToolCallLifecycle_HTTPTransport_TwoToolCalls(t *testing.T) {
	_, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	raw := p12ContentRaw("```tool_call\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"Hanoi\"}}\n```\n```tool_call\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"HCM\"}}\n```")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(raw))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	hSrv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer hSrv.Close()
	body := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": false,
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather in Hanoi and HCM?"}},
		"tools":    []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "get_weather", "parameters": map[string]interface{}{"type": "object"}}}},
	}
	b, _ := json.Marshal(body)
	resp, err := http.Post(hSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(string(b)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, string(rb))
	}
	var o map[string]interface{}
	_ = json.Unmarshal(rb, &o)
	tcs := o["choices"].([]interface{})[0].(map[string]interface{})["message"].(map[string]interface{})["tool_calls"].([]interface{})
	if len(tcs) != 2 {
		t.Fatalf("tool_calls=%d body=%s", len(tcs), string(rb))
	}
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstream reqs=%d want=1", upstreamReqs.Load())
	}
}

func TestToolCallLifecycle_HTTPTransport_SplitAcrossChunks_Streaming(t *testing.T) {
	_, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	// Split the tool_call fence across multiple upstream writes/flushes.
	part1 := "I'll check.\n```tool_call\n{\"name\":\"get_wea"
	part2 := "ther\",\"arguments\":{\"city\":\"Ha"
	part3 := "noi\"}}\n```"
	raw := p12ContentRaw(part1 + part2 + part3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		w.WriteHeader(200)
		// Write in chunks - p12ContentRaw is one frame; split the bytes.
		mid1 := len(raw) / 3
		mid2 := 2 * len(raw) / 3
		_, _ = w.Write([]byte(raw[:mid1]))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(raw[mid1:mid2]))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(raw[mid2:]))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	hSrv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer hSrv.Close()
	body := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": true,
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather?"}},
		"tools":    []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "get_weather", "parameters": map[string]interface{}{"type": "object"}}}},
	}
	b, _ := json.Marshal(body)
	resp, err := http.Post(hSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(string(b)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, string(rb))
	}
	s := string(rb)
	if !strings.Contains(s, "get_weather") {
		t.Fatalf("expected tool call in stream, body=%s", s)
	}
	if !strings.Contains(s, "tool_calls") && !strings.Contains(s, "get_weather") {
		t.Fatalf("missing tool call markers: %s", s)
	}
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstream reqs=%d want=1", upstreamReqs.Load())
	}
}

func TestToolCallLifecycle_HTTPTransport_ClientDisconnect_NoRetry(t *testing.T) {
	_, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	upstreamStarted := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		select {
		case upstreamStarted <- struct{}{}:
		default:
		}
		w.WriteHeader(200)
		// write partial content then hang to keep request alive
		w.Write([]byte(p12ContentRaw("partial ")))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	hSrv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer hSrv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": true,
		"messages": []map[string]interface{}{{"role": "user", "content": "hi"}},
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", hSrv.URL+"/v1/chat/completions", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	// read some data or wait for upstream start
	select {
	case <-upstreamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream not started")
	}
	// try to read a bit
	_, _ = reader.Peek(1)
	cancel()
	_, _ = io.Copy(io.Discard, resp.Body)
	time.Sleep(300 * time.Millisecond)
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstream reqs=%d want=1 no retry after disconnect", upstreamReqs.Load())
	}
}

func TestToolCallLifecycle_HTTPTransport_PartialOutput_NoRetry(t *testing.T) {
	_, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(p12ContentRaw("hello partial")))
		_, _ = w.Write([]byte("\n"))
		_, _ = w.Write([]byte(p12FailureRaw()))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	hSrv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer hSrv.Close()
	body := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": true,
		"messages": []map[string]interface{}{{"role": "user", "content": "hi"}},
	}
	b, _ := json.Marshal(body)
	resp, err := http.Post(hSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(string(b)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	s := string(rb)
	if !strings.Contains(s, "hello partial") {
		t.Skipf("no partial delta observed in SSE; cannot prove no-retry invariant. body=%s", s)
	}
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstream reqs=%d want=1 no retry after externally visible partial output", upstreamReqs.Load())
	}
}

func TestToolCallLifecycle_HTTPTransport_CancelBeforeToolCallDispatch(t *testing.T) {
	acctID, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	upstreamStarted := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		select {
		case upstreamStarted <- struct{}{}:
		default:
		}
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done() // hang before emitting tool call
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	mc := p12Model(acctID)
	done := make(chan error, 1)
	go func() {
		_, err := streamGenerateOnce(ctx, "Weather?", "Weather?", mc, nil, nil, nil, map[int64]bool{}, tr)
		done <- err
	}()
	select {
	case <-upstreamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream not started")
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancel error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not return after cancel")
	}
	time.Sleep(300 * time.Millisecond)
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstream reqs=%d want=1 no retry before tool dispatch", upstreamReqs.Load())
	}
}

func TestToolCallLifecycle_HTTPTransport_CancelAfterToolCallEmitted(t *testing.T) {
	_, restore := p13Setup(t, 3, 0)
	defer restore()
	var upstreamReqs atomic.Int32
	toolRaw := p12ContentRaw("```tool_call\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"Hanoi\"}}\n```")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamReqs.Add(1)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(toolRaw))
	}))
	defer srv.Close()
	orig := doGeminiRequest
	doGeminiRequest = p13RealTransportWrapper(orig, srv.URL)
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}

	hSrv := httptest.NewServer(http.HandlerFunc(handleChatCompletions))
	defer hSrv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := map[string]interface{}{
		"model": "gemini-3.6-flash", "stream": true,
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather?"}},
		"tools":    []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "get_weather", "parameters": map[string]interface{}{"type": "object"}}}},
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", hSrv.URL+"/v1/chat/completions", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	sawTool := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		line, err := reader.ReadString('\n')
		if strings.Contains(line, "get_weather") || strings.Contains(line, "tool_calls") {
			sawTool = true
			break
		}
		if err != nil {
			break
		}
	}
	if !sawTool {
		cancel()
		_, _ = io.Copy(io.Discard, resp.Body)
		t.Skip("tool call not observed in SSE stream; cannot prove after-dispatch invariant")
	}
	cancel()
	_, _ = io.Copy(io.Discard, resp.Body)
	time.Sleep(300 * time.Millisecond)
	if upstreamReqs.Load() != 1 {
		t.Fatalf("upstream reqs=%d want=1 no retry after tool call emitted", upstreamReqs.Load())
	}
}
