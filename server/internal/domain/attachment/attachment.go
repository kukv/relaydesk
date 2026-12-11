// Package attachment はタスクへの添付のドメインモデル。本文とコメントの添付は、どちらもタスクに属する添付として持つ。
package attachment

import (
	"fmt"
	"mime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// MaxBytes は 1 つの添付の大きさの上限(10 MiB)。
const MaxBytes int64 = 10 << 20

const maxFileNameLength = 255

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid attachment id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// FileName は添付の名前。trim 後が 1〜255 文字で、制御文字(Cc)・書式文字(Cf。U+202E などの双方向制御や U+200B)・`/`・`\` を含まない。保存するのは trim 後の文字列。
type FileName struct {
	v string
}

func NewFileName(raw string) (FileName, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return FileName{}, fmt.Errorf("%w: file name must not be empty", domain.ErrValidation)
	}
	if utf8.RuneCountInString(s) > maxFileNameLength {
		return FileName{}, fmt.Errorf("%w: file name must be at most %d characters", domain.ErrValidation, maxFileNameLength)
	}
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '/' || r == '\\' }) {
		return FileName{}, fmt.Errorf("%w: file name must not contain control or format characters, '/' or '\\'", domain.ErrValidation)
	}
	return FileName{v: s}, nil
}

func (n FileName) String() string {
	return n.v
}

// ContentType は添付の種類(MIME タイプ)。種類は小文字にし、パラメータは残す(`text/html; charset=utf-8`)。
type ContentType struct {
	v string
}

func NewContentType(raw string) (ContentType, error) {
	mt, params, err := mime.ParseMediaType(raw)
	if err != nil || !strings.Contains(mt, "/") {
		return ContentType{}, fmt.Errorf("%w: invalid content type", domain.ErrValidation)
	}
	v := mime.FormatMediaType(mt, params)
	if v == "" {
		return ContentType{}, fmt.Errorf("%w: invalid content type", domain.ErrValidation)
	}
	return ContentType{v: v}, nil
}

func (c ContentType) String() string {
	return c.v
}

// IsInlineImage はブラウザでそのまま開いてよい画像か。png・jpeg・gif・webp だけで、SVG はスクリプトを含められるので除く。
func (c ContentType) IsInlineImage() bool {
	mt, _, _ := strings.Cut(c.v, ";")
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// Size は添付の大きさ(バイト)。1 以上 MaxBytes 以下。
type Size struct {
	v int64
}

func NewSize(n int64) (Size, error) {
	if n < 1 {
		return Size{}, fmt.Errorf("%w: file must not be empty", domain.ErrValidation)
	}
	if n > MaxBytes {
		return Size{}, fmt.Errorf("%w: file too large", domain.ErrValidation)
	}
	return Size{v: n}, nil
}

func (s Size) Int64() int64 {
	return s.v
}

// ObjectKey はオブジェクトストレージでの添付の置き場所。プロジェクトを入れないので、タスクを移しても変わらない。
type ObjectKey struct {
	v string
}

// KeyOf は workspaces/<ワークスペース>/attachments/<添付> の形のキーを返す。
func KeyOf(ws workspace.ID, id ID) ObjectKey {
	return ObjectKey{v: "workspaces/" + uuid.UUID(ws).String() + "/attachments/" + id.String()}
}

func (k ObjectKey) String() string {
	return k.v
}

// Attachment はタスクへの添付。中身はオブジェクトストレージの Key() に置く。At はアップロードした日時。
type Attachment struct {
	ID          ID
	WorkspaceID workspace.ID
	TaskID      task.ID
	Uploader    principal.Principal
	FileName    FileName
	ContentType ContentType
	Size        Size
	At          time.Time
}

// Create はタスクに添付を足す。id は呼び出し側が先に NewID で取る(オブジェクトを置くキーに要り、トランザクションを
// 再試行しても変えないため)。t が ps のプロジェクトのタスクでなければ ErrNotFound、PermTaskWrite が無ければ ErrForbidden。
func Create(ps access.ProjectScope, id ID, t task.Task, name FileName, ct ContentType, size Size, now time.Time) (Attachment, error) {
	if uuid.UUID(t.ProjectID) != ps.ProjectID() || uuid.UUID(t.WorkspaceID) != ps.Workspace().WorkspaceID() {
		return Attachment{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return Attachment{}, err
	}
	return Attachment{
		ID:          id,
		WorkspaceID: t.WorkspaceID,
		TaskID:      t.ID,
		Uploader:    ps.Workspace().Principal(),
		FileName:    name,
		ContentType: ct,
		Size:        size,
		At:          now,
	}, nil
}

// CanDelete は添付を消してよいか。PermTaskWrite が要る。
func (a Attachment) CanDelete(ps access.ProjectScope) error {
	return ps.Require(access.PermTaskWrite)
}

func (a Attachment) Key() ObjectKey {
	return KeyOf(a.WorkspaceID, a.ID)
}
