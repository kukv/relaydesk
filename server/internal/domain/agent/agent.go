// Package agent はワークスペースのメンバーになる AI エージェントを表す。
package agent

import (
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const maxInstructionsLength = 20000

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
	ModelOpus56   Model = "claude-opus-5-6"
	ModelSonnet56 Model = "claude-sonnet-5-6"
	ModelOpus55   Model = "claude-opus-5-5"
	ModelSonnet55 Model = "claude-sonnet-5-5"
	ModelHaiku55  Model = "claude-haiku-5-5"
	ModelFable52  Model = "claude-fable-5-2"

	DefaultModel = ModelOpus55
)

func ParseModel(raw string) (Model, error) {
	switch m := Model(raw); m {
	case ModelOpus56, ModelSonnet56, ModelOpus55, ModelSonnet55, ModelHaiku55, ModelFable52:
		return m, nil
	}
	return "", fmt.Errorf("%w: unknown model", domain.ErrValidation)
}

// Effort はモデルが考える深さ。
type Effort string

const (
	EffortLow    Effort = "low"
	EffortMedium Effort = "medium"
	EffortHigh   Effort = "high"
	EffortXhigh  Effort = "xhigh"
	EffortMax    Effort = "max"

	DefaultEffort = EffortHigh
)

func ParseEffort(raw string) (Effort, error) {
	switch e := Effort(raw); e {
	case EffortLow, EffortMedium, EffortHigh, EffortXhigh, EffortMax:
		return e, nil
	}
	return "", fmt.Errorf("%w: unknown effort", domain.ErrValidation)
}

// Instructions はエージェントの役割の指示文。空でもよい。
type Instructions string

func NewInstructions(raw string) (Instructions, error) {
	if utf8.RuneCountInString(raw) > maxInstructionsLength {
		return "", fmt.Errorf("%w: instructions must be at most %d characters", domain.ErrValidation, maxInstructionsLength)
	}
	return Instructions(raw), nil
}

// Agent はワークスペースのエージェント。Anthropic への認証はデプロイ全体の WIF で行うので、キーを持たない。
type Agent struct {
	ID           ID
	WorkspaceID  workspace.ID
	Name         Name
	DisplayName  user.DisplayName
	Model        Model
	Effort       Effort
	Instructions Instructions
	CreatedAt    time.Time
}

// Principal はエージェントとしての行為者を返す。
func (a Agent) Principal() principal.Principal {
	return principal.Principal{Kind: principal.KindAgent, ID: uuid.UUID(a.ID)}
}
