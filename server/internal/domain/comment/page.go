package comment

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// Cursor はコメントの一覧の中の位置(読んだ中で一番古いコメントの作成日時と ID)。続きはこの位置より古いものを返すので、
// 途中でコメントが増えても重複や欠落が起きない。ゼロ値は一番新しいところ。
type Cursor struct {
	createdAt time.Time
	id        ID
}

// CursorBefore は作成日時 createdAt のコメント id より古いものを読むカーソルを作る。日時は保存先の精度(マイクロ秒)で持つ。
func CursorBefore(createdAt time.Time, id ID) Cursor {
	return Cursor{createdAt: time.UnixMicro(createdAt.UnixMicro()).UTC(), id: id}
}

// ParseCursor は String が作った文字列を読む。形が違えば ErrValidation。
func ParseCursor(raw string) (Cursor, error) {
	invalid := fmt.Errorf("%w: invalid cursor", domain.ErrValidation)
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, invalid
	}
	rawTime, rawID, ok := strings.Cut(string(b), ":")
	if !ok {
		return Cursor{}, invalid
	}
	micro, err := strconv.ParseInt(rawTime, 10, 64)
	// 0 以下と、保存先の timestamptz に入らない先の日時は String が作らない(9999 年の終わりまで)。
	if err != nil || micro <= 0 || micro > 253402300799999999 {
		return Cursor{}, invalid
	}
	id, err := ParseID(rawID)
	if err != nil {
		return Cursor{}, invalid
	}
	return CursorBefore(time.UnixMicro(micro), id), nil
}

func (c Cursor) IsZero() bool { return c == Cursor{} }

func (c Cursor) CreatedAt() time.Time { return c.createdAt }

func (c Cursor) ID() ID { return c.id }

// String はカーソルを外に渡す文字列にする。ゼロ値は空文字。
func (c Cursor) String() string {
	if c.IsZero() {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.createdAt.UnixMicro(), 10) + ":" + c.id.String()))
}
