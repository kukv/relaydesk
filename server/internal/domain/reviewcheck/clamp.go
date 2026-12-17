// Package reviewcheck は自動レビューの確認に使う。
package reviewcheck

// Clamp は v を lo 以上 hi 以下に収めて返す。
func Clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
