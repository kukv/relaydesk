// Package calendar は時刻を持たない日付と、その期間の値オブジェクトを定義する。
package calendar

import (
	"fmt"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
)

const layout = "2006-01-02"

// Date は時刻を持たない日付(YYYY-MM-DD)。
type Date struct {
	t time.Time
}

// ParseDate は "2026-12-11" の形の日付を検証して返す。存在しない日付・別の形は ErrValidation。
func ParseDate(raw string) (Date, error) {
	t, err := time.Parse(layout, raw)
	if err != nil {
		return Date{}, fmt.Errorf("%w: date must be YYYY-MM-DD", domain.ErrValidation)
	}
	return Date{t: t}, nil
}

func (d Date) String() string {
	return d.t.Format(layout)
}

// Before は d が o より前の日かを返す。
func (d Date) Before(o Date) bool {
	return d.t.Before(o.t)
}

// Period は開始日と終了日の期間。どちらも無くてよく、両方あれば開始 ≤ 終了。
type Period struct {
	start, end       Date
	hasStart, hasEnd bool
}

// NewPeriod は期間を作る。両方あって開始が終了より後なら ErrValidation。
func NewPeriod(start Date, hasStart bool, end Date, hasEnd bool) (Period, error) {
	if hasStart && hasEnd && end.Before(start) {
		return Period{}, fmt.Errorf("%w: start date must not be after end date", domain.ErrValidation)
	}
	return Period{start: start, end: end, hasStart: hasStart, hasEnd: hasEnd}, nil
}

func (p Period) Start() (Date, bool) { return p.start, p.hasStart }
func (p Period) End() (Date, bool)   { return p.end, p.hasEnd }
