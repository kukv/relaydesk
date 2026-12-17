package reviewcheck_test

import (
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/reviewcheck"
)

func TestClamp(t *testing.T) {
	tests := []struct {
		name      string
		v, lo, hi int
		want      int
	}{
		{"範囲より下は lo", -5, 0, 10, 0},
		{"範囲より上は hi", 15, 0, 10, 10},
		{"範囲の中はそのまま", 5, 0, 10, 5},
		{"lo ちょうどはそのまま", 0, 0, 10, 0},
		{"hi ちょうどはそのまま", 10, 0, 10, 10},
		{"lo の 1 つ下は lo", -1, 0, 10, 0},
		{"hi の 1 つ上は hi", 11, 0, 10, 10},
		{"lo と hi が同じ", 3, 7, 7, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reviewcheck.Clamp(tt.v, tt.lo, tt.hi); got != tt.want {
				t.Errorf("Clamp(%d, %d, %d) = %d, want %d", tt.v, tt.lo, tt.hi, got, tt.want)
			}
		})
	}
}
