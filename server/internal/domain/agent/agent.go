// Package agent はワークスペースのメンバーになる AI エージェントを表す。
package agent

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	maxInstructionsLength = 20000
	maxAPIKeyLength       = 512
)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid agent id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Name はメンションに使う名前。ワークスペースの中でエージェント同士で一意。
type Name string

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func NewName(raw string) (Name, error) {
	if !namePattern.MatchString(raw) {
		return "", fmt.Errorf("%w: agent name must match %s", domain.ErrValidation, namePattern)
	}
	return Name(raw), nil
}

type Model string

const (
	ModelOpus55   Model = "claude-opus-5-5"
	ModelSonnet55 Model = "claude-sonnet-5-5"
	ModelHaiku55  Model = "claude-haiku-5-5"
	ModelFable52  Model = "claude-fable-5-2"

	DefaultModel = ModelOpus55
)

func ParseModel(raw string) (Model, error) {
	switch m := Model(raw); m {
	case ModelOpus55, ModelSonnet55, ModelHaiku55, ModelFable52:
		return m, nil
	}
	return "", fmt.Errorf("%w: unknown model", domain.ErrValidation)
}

// Instructions はエージェントの役割の指示文。空でもよい。
type Instructions string

func NewInstructions(raw string) (Instructions, error) {
	if utf8.RuneCountInString(raw) > maxInstructionsLength {
		return "", fmt.Errorf("%w: instructions must be at most %d characters", domain.ErrValidation, maxInstructionsLength)
	}
	return Instructions(raw), nil
}

// NewAPIKey は API キーを検証し、前後の空白を除いた値を返す。エラーの文にキーを入れない。
func NewAPIKey(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(v); n < 1 || n > maxAPIKeyLength {
		return "", fmt.Errorf("%w: api key must be 1-%d characters", domain.ErrValidation, maxAPIKeyLength)
	}
	if strings.ContainsFunc(v, unicode.IsSpace) {
		return "", fmt.Errorf("%w: api key must not contain whitespace", domain.ErrValidation)
	}
	return v, nil
}

// Agent は API キーを持たない。キーは封をして別に保存し、持っているかどうかだけを KeyConfigured で表す。
type Agent struct {
	ID            ID
	WorkspaceID   workspace.ID
	Name          Name
	DisplayName   user.DisplayName
	Model         Model
	Instructions  Instructions
	KeyConfigured bool
	CreatedAt     time.Time
}

// Principal はエージェントとしての行為者を返す。
func (a Agent) Principal() principal.Principal {
	return principal.Principal{Kind: principal.KindAgent, ID: uuid.UUID(a.ID)}
}
