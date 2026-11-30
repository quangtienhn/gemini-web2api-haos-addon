package app

import (
	"strings"
	"testing"
)

func TestParseToolCallsP0A_NoTool(t *testing.T) {
	clean, calls, err := parseToolCalls("Just a normal answer.")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 0 || clean != "Just a normal answer." {
		t.Fatalf("clean=%q calls=%d", clean, len(calls))
	}
}

func TestParseToolCallsP0A_TextBeforeFence(t *testing.T) {
	in := "Before\n```tool_call\n{\"name\":\"a\",\"arguments\":{}}\n```"
	clean, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 || calls[0].Function.Name != "a" {
		t.Fatalf("calls=%+v", calls)
	}
	if clean != "Before" {
		t.Fatalf("clean=%q", clean)
	}
}

func TestParseToolCallsP0A_TextAfterFence(t *testing.T) {
	in := "```tool_call\n{\"name\":\"a\",\"arguments\":{}}\n```\nAfter"
	clean, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 || clean != "After" {
		t.Fatalf("clean=%q calls=%+v", clean, calls)
	}
}

func TestParseToolCallsP0A_MultipleFences(t *testing.T) {
	in := "A\n```tool_call\n{\"name\":\"one\",\"arguments\":{\"x\":1}}\n```\nB\n```tool_call\n{\"name\":\"two\",\"arguments\":{\"y\":2}}\n```\nC"
	clean, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls=%d", len(calls))
	}
	if calls[0].Function.Name != "one" || calls[1].Function.Name != "two" {
		t.Fatalf("names=%q,%q", calls[0].Function.Name, calls[1].Function.Name)
	}
	if !strings.Contains(clean, "A") || !strings.Contains(clean, "B") || !strings.Contains(clean, "C") {
		t.Fatalf("clean=%q", clean)
	}
}

func TestParseToolCallsP0A_PartialFence(t *testing.T) {
	_, _, err := parseToolCalls("hello\n```tool_call\n{\"name\":\"x\"")
	if err == nil {
		t.Fatal("expected error for unclosed/partial fence")
	}
}

func TestParseToolCallsP0A_MalformedFence(t *testing.T) {
	_, _, err := parseToolCalls("```tool_call\n{not json}\n```")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestParseToolCallsP0A_MalformedFenceMixedWithText(t *testing.T) {
	// Reproduced bug: previously returned clean text and 0 calls, allowing HTTP 200 tool-call loss.
	clean, calls, err := parseToolCalls("I will check device status.\n```tool_call\n{\"name\":\"HassGetState\", \"arguments\": {bad}\n```\nPlease wait.")
	if err == nil {
		t.Fatalf("expected fail-safe error, got clean=%q calls=%+v", clean, calls)
	}
}

func TestParseToolCallsP0A_IncompleteArguments(t *testing.T) {
	_, _, err := parseToolCalls("```tool_call\n{\"name\":\"HassGetState\",\"arguments\":{\"entity_id\":\"light.kitchen\"}\n")
	if err == nil {
		t.Fatal("expected error for incomplete/unclosed fence")
	}
}

func TestParseToolCallsP0A_EmptyArguments(t *testing.T) {
	_, calls, err := parseToolCalls("```tool_call\n{\"name\":\"Ping\",\"arguments\":{}}\n```")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 || calls[0].Function.Arguments != "{}" {
		t.Fatalf("calls=%+v", calls)
	}
}

func TestParseToolCallsP0A_EscapedAndUnicode(t *testing.T) {
	in := "```tool_call\n{\"name\":\"Say\",\"arguments\":{\"text\":\"line1\\nline2 \\\"quoted\\\" café 温度\"}}\n```"
	_, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls=%d", len(calls))
	}
	if !strings.Contains(calls[0].Function.Arguments, "café") || !strings.Contains(calls[0].Function.Arguments, "温度") {
		t.Fatalf("args=%s", calls[0].Function.Arguments)
	}
}

func TestParseToolCallsP0A_ResemblesFenceButNotToolCall(t *testing.T) {
	// Inline mention, not at line boundary protocol position; should not be parsed as tool call.
	in := "Use the literal marker ```tool_call``` in docs, not as a real tool call."
	clean, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("should not parse inline mention as tool call: %+v", calls)
	}
	if clean != in {
		t.Fatalf("clean=%q", clean)
	}
}

func TestParseToolCallsP0A_FenceSplitAcrossSSEFrames(t *testing.T) {
	full := "I'll check.\n```tool_call\n{\"name\":\"HassGetState\",\"arguments\":{\"entity_id\":\"light.kitchen\"}}\n```"
	// Split into small chunks, including splitting the fence marker.
	chunks := []string{}
	for i := 0; i < len(full); i += 3 {
		end := i + 3
		if end > len(full) {
			end = len(full)
		}
		chunks = append(chunks, full[i:end])
	}
	var streamed strings.Builder
	g := newToolFenceGate(func(s string) { streamed.WriteString(s) }, nil)
	for _, c := range chunks {
		g.Push(c)
	}
	final, calls, err := parseToolCalls(full)
	if err != nil {
		t.Fatalf("parseToolCalls: %v", err)
	}
	if len(calls) != 1 || calls[0].Function.Name != "HassGetState" {
		t.Fatalf("calls=%+v", calls)
	}
	// End-of-stream behavior: server sends remainingOf(final, gate.Sent()).
	if rest := remainingOf(final, g.Sent()); rest != "" {
		streamed.WriteString(rest)
	}
	if strings.TrimSpace(streamed.String()) != strings.TrimSpace(final) {
		t.Fatalf("streamed=%q final=%q", streamed.String(), final)
	}
}

func TestParseToolCallsP0A_MissingName(t *testing.T) {
	_, _, err := parseToolCalls("```tool_call\n{\"arguments\":{\"x\":1}}\n```")
	if err == nil {
		t.Fatal("expected error for missing name")
	}
}

func TestParseToolCallsP0A_IndentedFence(t *testing.T) {
	clean, calls, err := parseToolCalls("Before\n  ```tool_call\n  {\"name\":\"a\",\"arguments\":{}}\n  ```\nAfter")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 || calls[0].Function.Name != "a" {
		t.Fatalf("calls=%+v", calls)
	}
	if !strings.Contains(clean, "Before") || !strings.Contains(clean, "After") {
		t.Fatalf("clean=%q", clean)
	}
}

func TestParseToolCallsP0A_CRLF(t *testing.T) {
	in := "Before\r\n```tool_call\r\n{\"name\":\"a\",\"arguments\":{\"x\":1}}\r\n```\r\nAfter"
	clean, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 || calls[0].Function.Name != "a" {
		t.Fatalf("calls=%+v", calls)
	}
	if !strings.Contains(clean, "Before") || !strings.Contains(clean, "After") {
		t.Fatalf("clean=%q", clean)
	}
}

func TestParseToolCallsP0A_TrailingWhitespaceAfterMarker(t *testing.T) {
	in := "```tool_call  \n{\"name\":\"a\",\"arguments\":{}}\n```"
	_, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls=%+v", calls)
	}
}

func TestParseToolCallsP0A_ConsecutiveFences(t *testing.T) {
	in := "```tool_call\n{\"name\":\"a\",\"arguments\":{}}\n```\n```tool_call\n{\"name\":\"b\",\"arguments\":{}}\n```"
	_, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls=%d", len(calls))
	}
}

func TestParseToolCallsP0A_PartialJSONArgs(t *testing.T) {
	_, _, err := parseToolCalls("```tool_call\n{\"name\":\"a\",\"arguments\":{\"x\":\n```")
	if err == nil {
		t.Fatal("expected error for partial/malformed JSON args")
	}
}

func TestParseToolCallsP0A_NullBody(t *testing.T) {
	_, _, err := parseToolCalls("```tool_call\nnull\n```")
	if err == nil {
		t.Fatal("expected error for null tool_call body")
	}
}

func TestParseToolCallsP0A_FenceLikeInNormalTextNoFalsePositive(t *testing.T) {
	// Inline mention should not be parsed (not at line boundary).
	in := "Please explain what ```tool_call``` means in markdown."
	clean, calls, err := parseToolCalls(in)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 0 || clean != in {
		t.Fatalf("clean=%q calls=%+v", clean, calls)
	}
}
