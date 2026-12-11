// Package search はキーワード検索の値オブジェクト。
package search

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kukv/relaydesk/server/internal/domain"
)

const maxQueryLength = 100

// Query は検索のキーワード。trim 後 1〜100 文字。
type Query struct {
	v string
}

func NewQuery(raw string) (Query, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxQueryLength {
		return Query{}, fmt.Errorf("%w: search query must be between 1 and %d characters", domain.ErrValidation, maxQueryLength)
	}
	return Query{v: v}, nil
}

func (q Query) String() string {
	return q.v
}

// LikePattern は ILIKE ... ESCAPE '\' に渡す部分一致のパターンを返す。\ % _ は文字そのものとして引けるようエスケープする。
func (q Query) LikePattern() string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q.v) + "%"
}

// Excerpt は text のうち、q に最初に一致した位置の前後 width 文字(rune)を切り出し、切った側に … を付ける。
// 大文字小文字は区別しない。一致しなければ先頭から 2*width 文字を返す(切ったら末尾に …)。
func Excerpt(text string, q Query, width int) string {
	runes := []rune(text)
	start, end := 0, min(len(runes), 2*width)
	if i := indexFold(runes, []rune(q.v)); i >= 0 {
		start, end = max(0, i-width), min(len(runes), i+utf8.RuneCountInString(q.v)+width)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

// indexFold は runes の中で sub が最初に一致する rune の位置を、大文字小文字を区別せず探す(無ければ -1)。
// 1 文字ずつ小文字にするので、位置は元の文字列と一致する。
func indexFold(runes, sub []rune) int {
	lower := func(rs []rune) []rune {
		out := make([]rune, len(rs))
		for i, r := range rs {
			out[i] = unicode.ToLower(r)
		}
		return out
	}
	hay, needle := lower(runes), lower(sub)
	for i := 0; i+len(needle) <= len(hay); i++ {
		if string(hay[i:i+len(needle)]) == string(needle) {
			return i
		}
	}
	return -1
}
