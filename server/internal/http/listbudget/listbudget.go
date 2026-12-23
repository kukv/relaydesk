// Package listbudget は一覧の 1 回の応答を、件数に加えてバイト数でも抑える。REST と MCP が共に使う。
package listbudget

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Fit は items のうち、JSON にした大きさの合計が budget バイトに収まる先頭の件数を返す。続きを読み進められるように、
// 1 件目は budget を超えても数える。
func Fit[T any](items []T, budget int) (int, error) {
	total := 0
	for i, item := range items {
		b, err := json.Marshal(item)
		if err != nil {
			return 0, fmt.Errorf("marshal list item: %w", err)
		}
		if total += len(b) + 1; total > budget && i > 0 { // +1 は区切りのカンマ。
			return i, nil
		}
	}
	return len(items), nil
}

// FitLatest は Fit を末尾(新しい方)から数える。古い順に並んだ items のうち、budget に収まる末尾の件数を返す。
func FitLatest[T any](items []T, budget int) (int, error) {
	latest := slices.Clone(items)
	slices.Reverse(latest)
	return Fit(latest, budget)
}
