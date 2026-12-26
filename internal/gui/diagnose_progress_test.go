package gui

import (
	"reflect"
	"testing"
)

type diagnoseStepEvent struct {
	step, total int
	label       string
}

func collectDiagnoseSteps(t *testing.T, lines []string) []diagnoseStepEvent {
	t.Helper()
	var got []diagnoseStepEvent
	onStep := func(step, total int, label string) {
		got = append(got, diagnoseStepEvent{step: step, total: total, label: label})
	}
	progress := makeDiagnoseProgress(onStep)
	for _, line := range lines {
		progress(line)
	}
	return got
}

func TestDiagnoseProgressSequenceAndLabels(t *testing.T) {
	got := collectDiagnoseSteps(t, []string{
		"== udp-server-name",
		"connect: ok in 42ms",
		"download 16 KiB: ok, 12.5 MiB/s",
		"upload 64 KiB: ok, 3.0 MiB/s",
		"udp: ok, 20 of 20 answered, 4ms round trip",
		"udp size 1350 B: upload 10/10, download 10/10",
	})
	want := []diagnoseStepEvent{
		{step: 2, total: 4, label: "handshake"},
		{step: 3, total: 4, label: "transfer"},
		{step: 4, total: 4, label: "udp"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %+v, want %+v", got, want)
	}
	for _, l := range []Localizer{NewLocalizer(LangEN), NewLocalizer(LangRU)} {
		for _, ev := range want {
			if translated := l.StepLabel(ev.label); translated == "" {
				t.Fatalf("%v: empty translation for step label %q", l.Lang, ev.label)
			}
		}
	}
}

func TestDiagnoseProgressIgnoresNamesAndErrors(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{name: "server name udp", line: "== udp server"},
		{name: "server name connect ok", line: "== connect: ok in 1ms"},
		{name: "server name download", line: "== download 16 KiB"},
		{name: "server name upload handshake", line: "== upload handshake"},
		{name: "connect error with keywords", line: "connect: FAILED: dial udp: download stream handshake failed"},
		{name: "indented hint with keywords", line: "  download handshake udp: retry"},
		{name: "empty line", line: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := collectDiagnoseSteps(t, []string{tc.line}); len(got) != 0 {
				t.Fatalf("line %q advanced steps: %+v", tc.line, got)
			}
		})
	}
}

func TestDiagnoseProgressCutAndFailureStages(t *testing.T) {
	got := collectDiagnoseSteps(t, []string{
		"connect: ok in 8ms",
		"download 16 KiB: CUT after 1 KiB: stream reset",
		"upload 64 KiB: CUT before server acknowledged all 64 KiB: broken pipe",
		"udp: FAILED: no reply",
		"download 256 KiB: ok, too late",
	})
	want := []diagnoseStepEvent{
		{step: 2, total: 4, label: "handshake"},
		{step: 3, total: 4, label: "transfer"},
		{step: 4, total: 4, label: "udp"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %+v, want %+v", got, want)
	}
}
