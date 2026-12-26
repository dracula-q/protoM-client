package subscriptions

import (
	"math"
	"testing"
	"time"
)

func TestEffectiveIntervalSaturatesOversizedValues(t *testing.T) {
	const maxHours int64 = (1<<63 - 1) / int64(time.Hour)

	for _, hours := range []int{int(maxHours) + 1, math.MaxInt, int(^uint(0) >> 1)} {
		got := EffectiveInterval(hours)
		if got <= 0 {
			t.Fatalf("EffectiveInterval(%d) overflowed to %v", hours, got)
		}
		if want := time.Duration(maxHours) * time.Hour; got != want {
			t.Fatalf("EffectiveInterval(%d) = %v, want saturated %v", hours, got, want)
		}
	}

	if got := EffectiveInterval(1 << 30); got <= time.Hour {
		t.Fatalf("EffectiveInterval(1<<30) = %v, must stay above one hour", got)
	}
	if got := EffectiveInterval(0); got != DefaultIntervalHours*time.Hour {
		t.Fatalf("EffectiveInterval(0) = %v, want default", got)
	}
	if got := EffectiveInterval(-10); got != DefaultIntervalHours*time.Hour {
		t.Fatalf("EffectiveInterval(-10) = %v, want default", got)
	}
}
