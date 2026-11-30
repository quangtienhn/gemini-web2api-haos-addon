package app

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Mock-seam lifecycle test: stubs callGemini (upstream seam), exercises real HTTP handler,
// parseToolCalls, and OpenAI-compatible response shaping. It does NOT call real Gemini.
func TestToolCallLifecycleP0C_NonStreaming_MockUpstream(t *testing.T) {
	setupTraceHandlerTest(t)

	var calls atomic.Int32
	old := callGemini
	callGemini = func(ctx context.Context, prompt, latest string, mc ModelConfig, tools []map[string]interface{}, images []pendingUpload, onDelta, onReasoning func(string), trace *RequestTrace) (string, []ToolCall, *StreamResult, error) {
		n := calls.Add(1)
		trace.MarkUpstreamRequestStart()
		trace.MarkFirstUpstreamByte()
		trace.MarkFirstParsedFrame()
		trace.MarkUpstreamFinished()
		if n == 1 {
			// Simulate Gemini emitting tool_call fence.
			raw := "I'll check.\n```tool_call\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"Hanoi\"}}\n```"
			trace.MarkFirstSemanticDelta()
			return raw, []ToolCall{{ID: "call_1", Type: "function", Function: ToolCallFunction{Name: "get_weather", Arguments: `{"city":"Hanoi"}`}}}, &StreamResult{Raw: raw, UpstreamModel: "3.6 Flash"}, nil
		}
		// Follow-up after tool result.
		raw := "It is sunny in Hanoi."
		trace.MarkFirstSemanticDelta()
		return raw, nil, &StreamResult{Raw: raw, UpstreamModel: "3.6 Flash"}, nil
	}
	t.Cleanup(func() { callGemini = old })

	// Step 1: user asks, model should return tool_calls.
	body1 := map[string]interface{}{
		"model":    "gemini-3.6-flash",
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather in Hanoi?"}},
		"tools": []map[string]interface{}{{
			"type": "function",
			"function": map[string]interface{}{
				"name":       "get_weather",
				"parameters": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"city": map[string]interface{}{"type": "string"}}},
			},
		}},
		"stream": false,
	}
	b1, _ := json.Marshal(body1)
	w1 := httptest.NewRecorder()
	r1 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(b1)))
	handleChatCompletions(w1, r1)
	if w1.Code != 200 {
		t.Fatalf("step1 status=%d body=%s", w1.Code, w1.Body.String())
	}
	var resp1 map[string]interface{}
	if err := json.Unmarshal(w1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("step1 json: %v body=%s", err, w1.Body.String())
	}
	choices1 := resp1["choices"].([]interface{})
	msg1 := choices1[0].(map[string]interface{})["message"].(map[string]interface{})
	if choices1[0].(map[string]interface{})["finish_reason"] != "tool_calls" {
		t.Fatalf("finish_reason=%v body=%s", choices1[0].(map[string]interface{})["finish_reason"], w1.Body.String())
	}
	tcs, ok := msg1["tool_calls"].([]interface{})
	if !ok || len(tcs) != 1 {
		t.Fatalf("tool_calls=%v body=%s", msg1["tool_calls"], w1.Body.String())
	}
	tc0 := tcs[0].(map[string]interface{})
	fn0 := tc0["function"].(map[string]interface{})
	if fn0["name"] != "get_weather" {
		t.Fatalf("tool name=%v", fn0["name"])
	}

	// Step 2: send tool result, expect final answer.
	body2 := map[string]interface{}{
		"model": "gemini-3.6-flash",
		"messages": []map[string]interface{}{
			{"role": "user", "content": "Weather in Hanoi?"},
			{"role": "assistant", "tool_calls": []map[string]interface{}{{
				"id": tc0["id"], "type": "function",
				"function": map[string]interface{}{"name": "get_weather", "arguments": fn0["arguments"]},
			}}},
			{"role": "tool", "tool_call_id": tc0["id"], "content": "{\"temp_c\":32,\"condition\":\"sunny\"}"},
		},
		"tools":  body1["tools"],
		"stream": false,
	}
	b2, _ := json.Marshal(body2)
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(b2)))
	handleChatCompletions(w2, r2)
	if w2.Code != 200 {
		t.Fatalf("step2 status=%d body=%s", w2.Code, w2.Body.String())
	}
	var resp2 map[string]interface{}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("step2 json: %v body=%s", err, w2.Body.String())
	}
	choices2 := resp2["choices"].([]interface{})
	msg2 := choices2[0].(map[string]interface{})["message"].(map[string]interface{})
	if choices2[0].(map[string]interface{})["finish_reason"] != "stop" {
		t.Fatalf("step2 finish=%v body=%s", choices2[0].(map[string]interface{})["finish_reason"], w2.Body.String())
	}
	content, _ := msg2["content"].(string)
	if !strings.Contains(strings.ToLower(content), "sunny") {
		t.Fatalf("step2 content=%q", content)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls.Load())
	}
}
func TestToolCallLifecycleP0C_MalformedFence_Returns502_MockUpstream(t *testing.T) {
	setupTraceHandlerTest(t)
	var calls atomic.Int32
	old := callGemini
	callGemini = func(ctx context.Context, prompt, latest string, mc ModelConfig, tools []map[string]interface{}, images []pendingUpload, onDelta, onReasoning func(string), trace *RequestTrace) (string, []ToolCall, *StreamResult, error) {
		calls.Add(1)
		trace.MarkUpstreamRequestStart()
		trace.MarkUpstreamFinished()
		raw := "Checking\n```tool_call\n{\"name\":\"get_weather\",\"arguments\":{bad}\n```\nDone"
		res := &StreamResult{Raw: raw, UpstreamModel: "3.6 Flash"}
		text, tcs, perr := parseToolCalls(raw)
		if perr != nil {
			return "", nil, res, perr
		}
		return text, tcs, res, nil
	}
	t.Cleanup(func() { callGemini = old })

	body := map[string]interface{}{
		"model":    "gemini-3.6-flash",
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather?"}},
		"tools":    []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "get_weather", "parameters": map[string]interface{}{"type": "object"}}}},
		"stream":   false,
	}
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(b)))
	handleChatCompletions(w, r)
	if w.Code == 200 {
		t.Fatalf("expected non-200 for malformed tool fence, got 200 body=%s", w.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("expected no retry/duplicate upstream call, got %d", calls.Load())
	}
}

func TestToolCallLifecycleP0C_TwoToolCalls_MockUpstream(t *testing.T) {
	setupTraceHandlerTest(t)
	old := callGemini
	callGemini = func(ctx context.Context, prompt, latest string, mc ModelConfig, tools []map[string]interface{}, images []pendingUpload, onDelta, onReasoning func(string), trace *RequestTrace) (string, []ToolCall, *StreamResult, error) {
		trace.MarkUpstreamRequestStart()
		trace.MarkUpstreamFinished()
		raw := "```tool_call\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"Hanoi\"}}\n```\n```tool_call\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"HCM\"}}\n```"
		return raw, []ToolCall{
			{ID: "call_1", Type: "function", Function: ToolCallFunction{Name: "get_weather", Arguments: `{"city":"Hanoi"}`}},
			{ID: "call_2", Type: "function", Function: ToolCallFunction{Name: "get_weather", Arguments: `{"city":"HCM"}`}},
		}, &StreamResult{Raw: raw, UpstreamModel: "3.6 Flash"}, nil
	}
	t.Cleanup(func() { callGemini = old })

	body := map[string]interface{}{
		"model":    "gemini-3.6-flash",
		"messages": []map[string]interface{}{{"role": "user", "content": "Weather in Hanoi and HCM?"}},
		"tools":    []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "get_weather", "parameters": map[string]interface{}{"type": "object"}}}},
		"stream":   false,
	}
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(b)))
	handleChatCompletions(w, r)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	choices := resp["choices"].([]interface{})
	msg := choices[0].(map[string]interface{})["message"].(map[string]interface{})
	tcs := msg["tool_calls"].([]interface{})
	if len(tcs) != 2 {
		t.Fatalf("tool_calls=%d body=%s", len(tcs), w.Body.String())
	}
}
