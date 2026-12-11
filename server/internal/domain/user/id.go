package user

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid user id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// User は登録済みの利用者。
type User struct {
	ID      ID
	Subject AuthSubject
}
