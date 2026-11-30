package app

import (
	"strings"
	"testing"
)

func TestParseToolCallsRegression(t *testing.T) {
	text := "Let me search.\n```tool_call\n{\"name\":\"web_search\",\"arguments\":{\"query\":\"hello\"}}\n```\nDone."
	clean, calls, err := parseToolCalls(text)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Function.Name != "web_search" {
		t.Fatalf("wrong name: %s", calls[0].Function.Name)
	}
	if !strings.Contains(clean, "Let me search.") || !strings.Contains(clean, "Done.") {
		t.Fatalf("clean text lost: %q", clean)
	}

	// malformed block is fail-safe: must not silently become normal text/empty success
	bad := "```tool_call\n{not json}\n```"
	_, _, err = parseToolCalls(bad)
	if err == nil {
		t.Fatalf("malformed tool_call fence should return error")
	}

	// multiple blocks
	multi := "```tool_call\n{\"name\":\"a\",\"arguments\":{}}\n```\n```tool_call\n{\"name\":\"b\",\"arguments\":{}}\n```"
	_, cc, err := parseToolCalls(multi)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(cc) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(cc))
	}
}
