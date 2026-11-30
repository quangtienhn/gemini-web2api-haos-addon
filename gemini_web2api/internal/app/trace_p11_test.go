package app

import "testing"

func TestTraceP11_FinishAttemptRetryAccounting(t *testing.T) {
	tr := newRequestTrace("chat.completions", "m", true)
	tr.StartAttempt()
	tr.FinishAttempt(500, "upstream_status", "attempt_1_status_500", 0)
	tr.StartAttempt()
	tr.FinishAttempt(200, "", "", 0)
	m := tr.SnapshotMap()
	if m["upstream_attempts"].(int) != 2 {
		t.Fatalf("upstream_attempts=%v", m["upstream_attempts"])
	}
	if m["retry_count"].(int) != 1 {
		t.Fatalf("retry_count=%v", m["retry_count"])
	}
	ats := m["attempt_timings"].([]map[string]interface{})
	if len(ats) != 2 {
		t.Fatalf("attempt_timings=%d", len(ats))
	}
	if ats[1]["retry_reason"].(string) != "" {
		t.Fatalf("last attempt should not be retry")
	}
}

func TestTraceP11_LastAttemptNoRetryIncrement(t *testing.T) {
	tr := newRequestTrace("chat.completions", "m", true)
	tr.StartAttempt()
	tr.FinishAttempt(500, "upstream_status", "attempt_1_status_500", 0)
	tr.StartAttempt()
	tr.FinishAttempt(502, "upstream_status", "", 0) // last, no retry
	m := tr.SnapshotMap()
	if m["retry_count"].(int) != 1 {
		t.Fatalf("retry_count=%v", m["retry_count"])
	}
	if m["upstream_attempts"].(int) != 2 {
		t.Fatalf("upstream_attempts=%v", m["upstream_attempts"])
	}
}

func TestTraceP11_NoRetrySuccessFirst(t *testing.T) {
	tr := newRequestTrace("chat.completions", "m", false)
	tr.StartAttempt()
	tr.FinishAttempt(200, "", "", 0)
	m := tr.SnapshotMap()
	if m["retry_count"].(int) != 0 {
		t.Fatalf("retry_count=%v", m["retry_count"])
	}
	if m["upstream_attempts"].(int) != 1 {
		t.Fatalf("upstream_attempts=%v", m["upstream_attempts"])
	}
}
