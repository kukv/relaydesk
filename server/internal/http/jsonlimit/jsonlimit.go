// Package jsonlimit は、JSON の本文を構造体へ復号する前に、値の数で断るための検査。
package jsonlimit

// MaxValues は REST の 1 つの本文に許す値の数(TooManyValues の数え方)の上限。
//
// 正当な要求でいちばん多いのはタスクの約 21,400(プロパティ 200 件がどれも選択肢 100 件をすべて選び、ラベルが 500 件、
// 担当者が 100 件)。人のプロパティと担当者は件数に上限が無いので、1 つにつき 100 件までと見積もっている。httpapi の TestJSONBodyLimits が、どの経路の本文も収まることを確かめる。
//
// 復号した値は、いちばん膨らむタスクのプロパティ(値を map で持つ)を上限まで並べて 4.6MB(実測)。
const MaxValues = 25_000

// TooManyValues は body の値の数が limit を超えるかを返す。文字列の外の , [ { を数える(配列の要素とオブジェクトの欄は
// どれもこの 1 つの直後に来るので、値の数はこれを超えない)。割り当てをせずに走査するだけで、JSON の形の正しさは見ない
// (正しくない JSON は、復号が展開を始める前に断る)。
func TooManyValues(body []byte, limit int) bool {
	n, inString := 0, false
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case inString && c == '\\':
			i++
		case c == '"':
			inString = !inString
		case !inString && (c == ',' || c == '[' || c == '{'):
			if n++; n > limit {
				return true
			}
		}
	}
	return false
}
