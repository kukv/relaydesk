// Package outbox は送信箱(出来事を変更と同じトランザクションで書き、後で JetStream へ中継する表)のユースケース。
package outbox

import "github.com/kukv/relaydesk/server/internal/domain/occurrence"

// Message は送信箱の未送信の 1 行。Payload は出来事の JSON。
type Message struct {
	ID      occurrence.ID
	Payload []byte
}
