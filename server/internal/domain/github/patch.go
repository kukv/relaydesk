package github

import (
	"regexp"
	"strconv"
	"strings"
)

// NewReviewComment はレビューに付ける行のコメント 1 件。Line は差分の右側(変更後)の行番号。
type NewReviewComment struct {
	Path string
	Line int
	Body string
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// RightLines は unified diff の patch から、右側(変更後)にコメントできる行(足した行と hunk の中の文脈の行)の行番号を
// 返す。削除した行と `\ No newline at end of file` は数えない。GitHub は差分の外の行が 1 件でもあるとレビュー全体を
// 断るので、読めない patch は一部だけ信じず、空を返す(nil は返さない)。
func RightLines(patch string) map[int]bool {
	lines := map[int]bool{}
	var line, oldLeft, newLeft int
	inHunk := false // 行数が残っている hunk の中
	seenHunk := false
	for raw := range strings.SplitSeq(strings.TrimSuffix(patch, "\n"), "\n") {
		if m := hunkHeader.FindStringSubmatch(raw); m != nil && !inHunk {
			oldLeft, newLeft = atoiOr(m[2], 1), atoiOr(m[4], 1)
			line = atoiOr(m[3], 0)
			inHunk, seenHunk = oldLeft > 0 || newLeft > 0, true
			continue
		}
		if !seenHunk {
			return map[int]bool{}
		}
		if strings.HasPrefix(raw, `\`) {
			continue
		}
		if !inHunk || raw == "" {
			return map[int]bool{}
		}
		switch raw[0] {
		case ' ':
			lines[line] = true
			line++
			oldLeft--
			newLeft--
		case '+':
			lines[line] = true
			line++
			newLeft--
		case '-':
			oldLeft--
		default:
			return map[int]bool{}
		}
		if oldLeft < 0 || newLeft < 0 {
			return map[int]bool{}
		}
		inHunk = oldLeft > 0 || newLeft > 0
	}
	return lines
}

// atoiOr は s を整数にする。空なら def。
func atoiOr(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}
