package calendar_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
)

func date(t *testing.T, raw string) calendar.Date {
	t.Helper()
	d, err := calendar.ParseDate(raw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestParseDate(t *testing.T) {
	if got := date(t, "2026-12-11").String(); got != "2026-12-11" {
		t.Errorf("String() = %q", got)
	}
	for _, raw := range []string{"2026-02-30", "2026/12/11", "", "2026-12-11T00:00:00Z"} {
		if _, err := calendar.ParseDate(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseDate(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestNewPeriod(t *testing.T) {
	d1, d2 := date(t, "2026-12-11"), date(t, "2026-12-12")
	if _, err := calendar.NewPeriod(d2, true, d1, true); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("start > end: err = %v, want ErrValidation", err)
	}
	if _, err := calendar.NewPeriod(d1, true, d1, true); err != nil {
		t.Errorf("start == end: %v", err)
	}
	// 片方だけなら前後を比べない。
	p, err := calendar.NewPeriod(d2, true, calendar.Date{}, false)
	if err != nil {
		t.Fatalf("start only: %v", err)
	}
	if s, ok := p.Start(); !ok || s != d2 {
		t.Errorf("Start() = %v, %v", s, ok)
	}
	if _, ok := p.End(); ok {
		t.Error("End() must be absent")
	}
	if _, err := calendar.NewPeriod(calendar.Date{}, false, d1, true); err != nil {
		t.Errorf("end only: %v", err)
	}
}
