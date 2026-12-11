// Package principal は操作の行為者(人・エージェント)を表す。user など他のドメインパッケージを import しない。
package principal

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

type Kind string

const (
	KindUser  Kind = "user"
	KindAgent Kind = "agent"
)

func ParseKind(raw string) (Kind, error) {
	switch k := Kind(raw); k {
	case KindUser, KindAgent:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid principal kind %q", domain.ErrValidation, raw)
}

func (k Kind) IsUser() bool  { return k == KindUser }
func (k Kind) IsAgent() bool { return k == KindAgent }

// Principal は種類と ID の組。ID の意味は Kind が決める。
type Principal struct {
	Kind Kind
	ID   uuid.UUID
}
