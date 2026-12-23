package task

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

// maxPageSize は一覧(タスク・コメント・履歴)の 1 ページに入れる件数の上限で、指定しないときの数でもある。
const maxPageSize = 100

// PageSize は一覧の 1 ページの件数。ゼロ値は上限と同じ件数。
type PageSize struct{ v int }

// NewPageSize は 1〜100 の件数を作る。範囲の外は ErrValidation。
func NewPageSize(n int) (PageSize, error) {
	if n < 1 || n > maxPageSize {
		return PageSize{}, fmt.Errorf("%w: limit must be between 1 and %d", domain.ErrValidation, maxPageSize)
	}
	return PageSize{v: n}, nil
}

func (s PageSize) Int() int {
	if s.v == 0 {
		return maxPageSize
	}
	return s.v
}

// Cursor は一覧の中の位置(直前のページの最後のタスクのプロジェクトと番号)。続きはこの位置より後ろから返すので、
// 途中でタスクが増減しても重複や欠落が起きにくい。ゼロ値は先頭。
type Cursor struct {
	project project.ID
	number  Number
}

// CursorAfter はプロジェクト pid の番号 n のタスクの次から読むカーソルを作る。
func CursorAfter(pid project.ID, n Number) Cursor { return Cursor{project: pid, number: n} }

// ParseCursor は String が作った文字列を読む。形が違えば ErrValidation。
func ParseCursor(raw string) (Cursor, error) {
	invalid := fmt.Errorf("%w: invalid cursor", domain.ErrValidation)
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, invalid
	}
	rawProject, rawNumber, ok := strings.Cut(string(b), ":")
	if !ok {
		return Cursor{}, invalid
	}
	pid, err := project.ParseID(rawProject)
	if err != nil {
		return Cursor{}, invalid
	}
	n, err := strconv.ParseInt(rawNumber, 10, 32)
	if err != nil || n < 1 {
		return Cursor{}, invalid
	}
	return Cursor{project: pid, number: Number{v: int(n)}}, nil
}

func (c Cursor) IsZero() bool { return c == Cursor{} }

func (c Cursor) Project() project.ID { return c.project }

func (c Cursor) Number() Number { return c.number }

// String はカーソルを外に渡す文字列にする。ゼロ値は空文字。
func (c Cursor) String() string {
	if c.IsZero() {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(c.project.String() + ":" + strconv.Itoa(c.number.Int())))
}
