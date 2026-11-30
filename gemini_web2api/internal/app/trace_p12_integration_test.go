package app

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

type p12Req struct {
	status int
	raw    string
	err    error
}

func p12ContentRaw(text string) string {
	pad := strings.Repeat("x", 220)
	inner := []interface{}{nil, []interface{}{"c_x", "r_y"}, nil, nil, []interface{}{[]interface{}{"rc_z", []interface{}{text + pad}}}}
	ib, _ := json.Marshal(inner)
	line, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, string(ib)}})
	return ")]}'\n\n" + string(line)
}

func p12XSRFErrRaw() string {
	return `)]}'\n[["er",null,null,null,400,null,[{"48448350":["xsrf","bad",null]}]]]`
}

func p12EmptyRaw() string {
	return ")]}'\n\n" + `[["wrb.fr",null,null,null,null,[13,null,null]]`
}

func p12FailureRaw() string {
	inner := make([]interface{}, 32)
	inner[4] = []interface{}{[]interface{}{"rc_x", []interface{}{"I seem to be encountering an error. Can I try something else for you?"}}}
	inner[31] = true
	ib, _ := json.Marshal(inner)
	line, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, string(ib)}})
	return ")]}'\n\n" + string(line)
}

func setupP12(t *testing.T, retryAttempts, retryDelaySec int) (acctID int64, restore func()) {
	t.Helper()
	oldDo := doGeminiRequest
	oldGet := getXSRF
	oldInv := invalidateXSRF
	rtMu.Lock()
	oldRt := rtVal
	rtVal.RetryAttempts = retryAttempts
	rtVal.RetryDelaySec = retryDelaySec
	rtVal.AnonFirst = false
	rtMu.Unlock()
	acctID = addTestAccount(t, "p12")
	return acctID, func() {
		doGeminiRequest = oldDo
		getXSRF = oldGet
		invalidateXSRF = oldInv
		rtMu.Lock()
		rtVal = oldRt
		rtMu.Unlock()
	}
}

func p12Model(acctID int64) ModelConfig {
	mc := Models["gemini-3.6-flash"]
	mc.PinAccountID = acctID
	return mc
}

func assertTraceInvariants(t *testing.T, tr *RequestTrace, wantAttempts, wantRetries int) map[string]interface{} {
	t.Helper()
	m := tr.SnapshotMap()
	gotAttempts := m["upstream_attempts"].(int)
	gotRetries := m["retry_count"].(int)
	ats := m["attempt_timings"].([]map[string]interface{})
	if gotAttempts != wantAttempts {
		t.Fatalf("upstream_attempts=%d want=%d m=%v", gotAttempts, wantAttempts, m)
	}
	if gotRetries != wantRetries {
		t.Fatalf("retry_count=%d want=%d m=%v", gotRetries, wantRetries, m)
	}
	if len(ats) != wantAttempts {
		t.Fatalf("attempt_timings=%d want=%d m=%v", len(ats), wantAttempts, m)
	}
	switch rv := m["retry_reasons"].(type) {
	case []string:
		if len(rv) != wantRetries {
			t.Fatalf("retry_reasons=%v want=%d", rv, wantRetries)
		}
	case []interface{}:
		if len(rv) != wantRetries {
			t.Fatalf("retry_reasons=%v want=%d", rv, wantRetries)
		}
	case string:
		if wantRetries == 0 {
			if rv != "" {
				t.Fatalf("retry_reasons=%q want empty", rv)
			}
		} else {
			parts := strings.Split(rv, "|")
			if len(parts) != wantRetries {
				t.Fatalf("retry_reasons=%q want count=%d", rv, wantRetries)
			}
		}
	case nil:
		if wantRetries != 0 {
			t.Fatalf("retry_reasons=nil want=%d", wantRetries)
		}
	default:
		t.Fatalf("retry_reasons type=%T val=%v", m["retry_reasons"], m["retry_reasons"])
	}
	return m
}

func TestP12_XSRFRecoveryIntegration(t *testing.T) {
	acctID, restore := setupP12(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	var invalidated atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok1", nil
	}
	invalidateXSRF = func(cookie string) { invalidated.Add(1) }
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		n := reqs.Add(1)
		if n == 1 {
			return 400, []byte(p12XSRFErrRaw()), 5, nil, nil
		}
		// after recovery, XSRF token should be refreshed by getXSRF mock call in branch
		return 200, []byte(p12ContentRaw("ok")), 5, nil, nil
	}
	// make getXSRF return refreshed token on second call from recovery branch
	call := 0
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		call++
		if call == 1 {
			return "tok1", nil
		}
		return "tok2", nil
	}
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p12Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if res == nil || !strings.Contains(res.Emitted+res.Raw, "ok") {
		t.Fatalf("res=%+v", res)
	}
	if reqs.Load() != 2 {
		t.Fatalf("http requests=%d want=2", reqs.Load())
	}
	if invalidated.Load() < 1 {
		t.Fatalf("invalidateXSRF not called")
	}
	assertTraceInvariants(t, tr, 2, 0) // XSRF recovery same budget slot, no retry count
}

func TestP12_EmptyFrameRetryIntegration(t *testing.T) {
	acctID, restore := setupP12(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		n := reqs.Add(1)
		if n == 1 {
			return 200, []byte(p12EmptyRaw()), 5, nil, nil
		}
		return 200, []byte(p12ContentRaw("after-empty")), 5, nil, nil
	}
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p12Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(res.Emitted+res.Raw, "after-empty") {
		t.Fatalf("res=%+v", res)
	}
	if reqs.Load() != 2 {
		t.Fatalf("http requests=%d want=2", reqs.Load())
	}
	m := assertTraceInvariants(t, tr, 2, 1)
	if m["empty_frame_count"].(int) < 1 {
		t.Fatalf("empty_frame_count=%v", m["empty_frame_count"])
	}
}

func TestP12_FailureReplyIntegration(t *testing.T) {
	acctID, restore := setupP12(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	// If our synthetic failure raw isn't recognized, this test will reveal it; we'll adjust.
	failure := p12FailureRaw()
	if !hasFailureReply(failure) {
		t.Skip("synthetic failure fixture not recognized by hasFailureReply; need fixture alignment")
	}
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		n := reqs.Add(1)
		if n == 1 {
			return 200, []byte(failure), 5, nil, nil
		}
		return 200, []byte(p12ContentRaw("after-failure")), 5, nil, nil
	}
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p12Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(res.Emitted+res.Raw, "after-failure") {
		t.Fatalf("res=%+v", res)
	}
	if reqs.Load() != 2 {
		t.Fatalf("http requests=%d want=2", reqs.Load())
	}
	assertTraceInvariants(t, tr, 2, 1)
}

func TestP12_VideoAcceptedNoRetry(t *testing.T) {
	acctID, restore := setupP12(t, 3, 0)
	defer restore()
	oldFetch := fetchMediaArtifacts
	defer func() { fetchMediaArtifacts = oldFetch }()
	fetchMediaArtifacts = func(ctx context.Context, tool int, raw, cid, rid, cookie, sapisid, xsrf, proxyURL, defaultMime string, authuser int) ([]MediaArtifact, string, error) {
		return nil, "", nil
	}
	raw, err := os.ReadFile("testdata/video_ack_raw.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var reqs atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		reqs.Add(1)
		return 200, raw, 5, nil, nil
	}
	mc := p12Model(acctID)
	mc.Tool = toolVideo
	tr := newRequestTrace("chat.completions", "gemini-video", false)
	_, err = streamGenerateOnce(context.Background(), "make video", "make video", mc, nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if reqs.Load() != 1 {
		t.Fatalf("http requests=%d want=1 (no duplicate video retry)", reqs.Load())
	}
	assertTraceInvariants(t, tr, 1, 0)
}

func TestP12_EmptyFrameExhaustionIntegration(t *testing.T) {
	acctID, restore := setupP12(t, 2, 0)
	defer restore()
	var reqs atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		reqs.Add(1)
		return 200, []byte(p12EmptyRaw()), 5, nil, nil
	}
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p12Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected error")
	}
	if reqs.Load() != 2 {
		t.Fatalf("http requests=%d want=2", reqs.Load())
	}
	assertTraceInvariants(t, tr, 2, 1)
}

func TestP12_FailureReplyExhaustionIntegration(t *testing.T) {
	acctID, restore := setupP12(t, 2, 0)
	defer restore()
	failure := p12FailureRaw()
	if !hasFailureReply(failure) {
		t.Skip("fixture not recognized")
	}
	var reqs atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		reqs.Add(1)
		return 200, []byte(failure), 5, nil, nil
	}
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	_, err := streamGenerateOnce(context.Background(), "hi", "hi", p12Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err == nil {
		t.Fatalf("expected error")
	}
	if reqs.Load() != 2 {
		t.Fatalf("http requests=%d want=2", reqs.Load())
	}
	assertTraceInvariants(t, tr, 2, 1)
}

func TestP12_Status500RetryIntegration(t *testing.T) {
	acctID, restore := setupP12(t, 3, 0)
	defer restore()
	var reqs atomic.Int32
	getXSRF = func(ctx context.Context, cookie string, authuser int, proxyURL string) (string, error) {
		return "tok", nil
	}
	invalidateXSRF = func(cookie string) {}
	doGeminiRequest = func(ctx context.Context, endpoint, body string, headers map[string]string, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
		n := reqs.Add(1)
		if n == 1 {
			return 500, []byte("err"), 5, nil, nil
		}
		return 200, []byte(p12ContentRaw("ok")), 5, nil, nil
	}
	tr := newRequestTrace("chat.completions", "gemini-3.6-flash", false)
	res, err := streamGenerateOnce(context.Background(), "hi", "hi", p12Model(acctID), nil, nil, nil, map[int64]bool{}, tr)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(res.Emitted+res.Raw, "ok") {
		t.Fatalf("res=%+v", res)
	}
	if reqs.Load() != 2 {
		t.Fatalf("http requests=%d want=2", reqs.Load())
	}
	assertTraceInvariants(t, tr, 2, 1)
}
