package mobile

import (
	"encoding/json"
	"testing"
	"time"
)

func TestGetTrafficHistoryWindowJSONLimitsMarshaledSamples(t *testing.T) {
	ctrl := newTestController(t)
	t0 := time.Now().UTC().Add(-3 * time.Minute)
	for i := 0; i < 180; i++ {
		ctrl.throughput.RecordDetailed(t0.Add(time.Duration(i)*time.Second), int64(i*100), int64(i*250), 1, nil)
	}

	fullRaw := ctrl.GetTrafficHistoryJSON()
	windowRaw := ctrl.GetTrafficHistoryWindowJSON(60)
	var full, window []mobileTrafficSample
	if err := json.Unmarshal([]byte(fullRaw), &full); err != nil {
		t.Fatalf("unmarshal full history: %v", err)
	}
	if err := json.Unmarshal([]byte(windowRaw), &window); err != nil {
		t.Fatalf("unmarshal window history: %v", err)
	}
	if len(full) != 180 {
		t.Fatalf("expected 180 retained samples, got %d", len(full))
	}
	if len(window) == 0 || len(window) >= len(full) {
		t.Fatalf("window should keep a trailing subset, full=%d window=%d", len(full), len(window))
	}
	if len(window) > 62 {
		t.Fatalf("60s window kept too many 1s samples: %d", len(window))
	}
	if window[len(window)-1].TimestampMs != full[len(full)-1].TimestampMs {
		t.Fatalf("window must keep the latest sample")
	}
	if len(windowRaw) >= len(fullRaw) {
		t.Fatalf("window JSON should be smaller: window=%d full=%d", len(windowRaw), len(fullRaw))
	}

	var zero []mobileTrafficSample
	if err := json.Unmarshal([]byte(ctrl.GetTrafficHistoryWindowJSON(0)), &zero); err != nil {
		t.Fatalf("unmarshal zero window: %v", err)
	}
	if len(zero) != len(full) {
		t.Fatalf("window 0 should return full history, got %d want %d", len(zero), len(full))
	}

	if got := (*Controller)(nil).GetTrafficHistoryWindowJSON(60); got != "[]" {
		t.Fatalf("nil controller window = %q", got)
	}
	var negative []mobileTrafficSample
	if err := json.Unmarshal([]byte(ctrl.GetTrafficHistoryWindowJSON(-5)), &negative); err != nil {
		t.Fatalf("unmarshal negative window: %v", err)
	}
	if len(negative) != len(full) {
		t.Fatalf("negative window should return full history, got %d want %d", len(negative), len(full))
	}
}
