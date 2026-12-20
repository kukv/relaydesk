package db

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app/outbox"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// outboxRow は送信箱の 1 行(出来事 1 つ)。seq は書いた順の通し番号で、中継は未送信の行を seq 順に送る。
// 未送信の行を seq 順に引くため、sent_at IS NULL の部分索引を張る。
type outboxRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	Seq         int64     `gorm:"autoIncrement;not null;uniqueIndex:idx_outbox_seq;index:idx_outbox_unsent,where:sent_at IS NULL"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
	Payload     []byte    `gorm:"type:jsonb;not null"`
	CreatedAt   time.Time `gorm:"not null"`
	SentAt      *time.Time
}

func (outboxRow) TableName() string { return "outbox" }

// OutboxRepository は送信箱。
//
// 「読み取りのスコープ」の例外として、スコープを受け取らない。Record は出来事の行を足すだけの書き込みで、タスクや
// コメントを ProjectScope で変えたのと同じトランザクションの中で、apptask・appcomment の Service だけが呼ぶ。
// Unsent・MarkSent・PurgeSent は、ワークスペースをまたいで送信箱を中継・掃除する worker だけが呼び、中身は利用者に
// 返さない。
type OutboxRepository struct {
	DB *gorm.DB
}

var _ outbox.Store = (*OutboxRepository)(nil)

func NewOutboxRepository(gdb *gorm.DB) *OutboxRepository {
	return &OutboxRepository{DB: gdb}
}

// Record は出来事 o を未送信の行として足す。ctx のトランザクションに参加する。
func (r *OutboxRepository) Record(ctx context.Context, o occurrence.Occurrence) error {
	b, err := encodeOccurrence(o)
	if err != nil {
		return err
	}
	row := outboxRow{ID: uuid.UUID(o.ID), WorkspaceID: uuid.UUID(o.WorkspaceID), Payload: b, CreatedAt: o.At}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("record occurrence: %w", err)
	}
	return nil
}

// Unsent は未送信の行を seq 順に limit 件まで返す。
func (r *OutboxRepository) Unsent(ctx context.Context, limit int) ([]outbox.Message, error) {
	var rows []outboxRow
	err := conn(ctx, r.DB).Select("id", "payload").Where("sent_at IS NULL").Order("seq").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list unsent occurrences: %w", err)
	}
	out := make([]outbox.Message, 0, len(rows))
	for _, row := range rows {
		out = append(out, outbox.Message{ID: occurrence.ID(row.ID), Payload: row.Payload})
	}
	return out, nil
}

// MarkSent は ids の行を at に送信済みにする。送信済みの行は変えない。
func (r *OutboxRepository) MarkSent(ctx context.Context, ids []occurrence.ID, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	raw := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		raw = append(raw, uuid.UUID(id))
	}
	err := conn(ctx, r.DB).Model(&outboxRow{}).Where("id IN ? AND sent_at IS NULL", raw).Update("sent_at", at).Error
	if err != nil {
		return fmt.Errorf("mark occurrences sent: %w", err)
	}
	return nil
}

// PurgeSent は before より前に送信済みにした行を消し、消した行の数を返す。未送信の行は消さない。
func (r *OutboxRepository) PurgeSent(ctx context.Context, before time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("sent_at IS NOT NULL AND sent_at < ?", before).Delete(&outboxRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge sent occurrences: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// occurrenceJSON は送信箱の payload(出来事の JSON)。review はレビューの出来事だけが持つ。
type occurrenceJSON struct {
	ID          uuid.UUID    `json:"id"`
	WorkspaceID uuid.UUID    `json:"workspaceId"`
	ProjectID   uuid.UUID    `json:"projectId"`
	TaskID      uuid.UUID    `json:"taskId"`
	Kind        string       `json:"kind"`
	Actor       actorJSON    `json:"actor"`
	Changes     []changeJSON `json:"changes"`
	Review      string       `json:"review,omitempty"`
	Snapshot    snapshotJSON `json:"snapshot"`
	Depth       int          `json:"depth"`
	At          time.Time    `json:"at"`
}

// actorJSON は行為者。人・エージェント、依頼した人、ルールは、その種類の行為者のときだけ持つ。
type actorJSON struct {
	Kind       string         `json:"kind"`
	Principal  *principalJSON `json:"principal,omitempty"`
	OnBehalfOf *principalJSON `json:"onBehalfOf,omitempty"`
	RuleID     *uuid.UUID     `json:"ruleId,omitempty"`
}

type principalJSON struct {
	Kind string    `json:"kind"`
	ID   uuid.UUID `json:"id"`
}

// snapshotJSON はタスクの写し。プロパティの値は、型が無いと読み戻せないので型と組にする。pullRequests の無い
// payload(PR の数を持つ前に書いたもの)は 0 件として読む。
type snapshotJSON struct {
	Status       uuid.UUID                       `json:"status"`
	Labels       []uuid.UUID                     `json:"labels"`
	Properties   map[uuid.UUID]propertyValueJSON `json:"properties"`
	HasParent    bool                            `json:"hasParent"`
	PullRequests pullRequestCountsJSON           `json:"pullRequests"`
}

type pullRequestCountsJSON struct {
	Open   int `json:"open"`
	Draft  int `json:"draft"`
	Merged int `json:"merged"`
	Closed int `json:"closed"`
}

// propertyValueJSON はプロパティの値。hashed は、text・url の値をハッシュに置き換えた値(property.Value の Hashed)の印。
// 印の無い値(ハッシュにする前に書いた payload の text・url を含む)は生の値として読む。値の形では見分けない(生の値が
// ハッシュと同じ形の文字列のこともあるため)。
type propertyValueJSON struct {
	Type   string          `json:"type"`
	Value  json.RawMessage `json:"value"`
	Hashed bool            `json:"hashed,omitempty"`
}

func principalToJSON(kind *string, id *uuid.UUID) *principalJSON {
	if kind == nil || id == nil {
		return nil
	}
	return &principalJSON{Kind: *kind, ID: *id}
}

func principalFromJSON(p *principalJSON) (*string, *uuid.UUID) {
	if p == nil {
		return nil, nil
	}
	return &p.Kind, &p.ID
}

func encodeOccurrence(o occurrence.Occurrence) ([]byte, error) {
	changes := make([]changeJSON, 0, len(o.Changes))
	for _, c := range o.Changes {
		from, to := c.From, c.To
		if c.Field == activity.FieldBody {
			// 本文は最大 10 万字で、From と To に入ると NATS の max_payload(既定 1MB)を超えうる。
			// ルールのトリガーは「本文が変わった」ことしか見ないので、中身は null にして落とす。
			from, to = json.RawMessage(`null`), json.RawMessage(`null`)
		}
		changes = append(changes, changeJSON{Field: string(c.Field), From: from, To: to})
	}
	labels := make([]uuid.UUID, 0, len(o.Snapshot.Labels))
	for _, id := range o.Snapshot.Labels {
		labels = append(labels, uuid.UUID(id))
	}
	props := make(map[uuid.UUID]propertyValueJSON, len(o.Snapshot.Properties))
	for id, v := range o.Snapshot.Properties {
		props[uuid.UUID(id)] = propertyValueJSON{Type: string(v.Type()), Value: v.JSON(), Hashed: v.IsHashed()}
	}
	actor := actorJSON{
		Kind:       string(o.Actor.Kind),
		Principal:  principalToJSON(principalColumns(o.Actor.Principal)),
		OnBehalfOf: principalToJSON(principalColumns(o.Actor.OnBehalfOf)),
		RuleID:     optionalUUID(o.Actor.RuleID, o.Actor.RuleID != uuid.Nil),
	}
	b, err := json.Marshal(occurrenceJSON{
		ID:          uuid.UUID(o.ID),
		WorkspaceID: uuid.UUID(o.WorkspaceID),
		ProjectID:   uuid.UUID(o.ProjectID),
		TaskID:      uuid.UUID(o.TaskID),
		Kind:        string(o.Kind),
		Actor:       actor,
		Changes:     changes,
		Review:      string(o.Review),
		Snapshot: snapshotJSON{
			Status: uuid.UUID(o.Snapshot.Status), Labels: labels, Properties: props, HasParent: o.Snapshot.HasParent,
			PullRequests: pullRequestCountsJSON(o.Snapshot.PullRequests),
		},
		Depth: o.Depth,
		At:    o.At,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal occurrence: %w", err)
	}
	return b, nil
}

// DecodeOccurrence は送信箱の payload を出来事に戻す。worker が JetStream から受け取った出来事を読むのに使う。
func DecodeOccurrence(b []byte) (occurrence.Occurrence, error) {
	return decodeOccurrence(b)
}

func decodeOccurrence(b []byte) (occurrence.Occurrence, error) {
	corrupt := func(err error) (occurrence.Occurrence, error) {
		return occurrence.Occurrence{}, fmt.Errorf("corrupt occurrence: %v", err)
	}
	var raw occurrenceJSON
	if err := json.Unmarshal(b, &raw); err != nil {
		return corrupt(err)
	}
	kind, err := occurrence.ParseKind(raw.Kind)
	if err != nil {
		return corrupt(err)
	}
	actorKind, err := activity.ParseActorKind(raw.Actor.Kind)
	if err != nil {
		return corrupt(err)
	}
	who, err := principalFromColumns(principalFromJSON(raw.Actor.Principal))
	if err != nil {
		return corrupt(err)
	}
	onBehalf, err := principalFromColumns(principalFromJSON(raw.Actor.OnBehalfOf))
	if err != nil {
		return corrupt(err)
	}
	var review occurrence.Review
	if raw.Review != "" {
		if review, err = occurrence.ParseReview(raw.Review); err != nil {
			return corrupt(err)
		}
	}
	actor := activity.Actor{Kind: actorKind, Principal: who, OnBehalfOf: onBehalf}
	if raw.Actor.RuleID != nil {
		actor.RuleID = *raw.Actor.RuleID
	}
	changes := make([]activity.Change, 0, len(raw.Changes))
	for _, c := range raw.Changes {
		f, err := activity.ParseField(c.Field)
		if err != nil {
			return corrupt(err)
		}
		// jsonb は配列の区切りに空白を足して返すので、詰めて書いたときの形に戻す。
		from, err := compactJSON(c.From)
		if err != nil {
			return corrupt(err)
		}
		to, err := compactJSON(c.To)
		if err != nil {
			return corrupt(err)
		}
		changes = append(changes, activity.Change{Field: f, From: from, To: to})
	}
	labels := make([]label.ID, 0, len(raw.Snapshot.Labels))
	for _, id := range raw.Snapshot.Labels {
		labels = append(labels, label.ID(id))
	}
	props := make(map[property.ID]property.Value, len(raw.Snapshot.Properties))
	for id, pv := range raw.Snapshot.Properties {
		typ, err := property.ParseType(pv.Type)
		if err != nil {
			return corrupt(err)
		}
		def := property.Definition{Type: typ}
		decode := def.DecodeStored
		if pv.Hashed {
			decode = def.DecodeHashed
		}
		v, err := decode(pv.Value)
		if err != nil {
			return corrupt(err)
		}
		props[property.ID(id)] = v
	}
	return occurrence.Occurrence{
		ID:          occurrence.ID(raw.ID),
		WorkspaceID: workspace.ID(raw.WorkspaceID),
		ProjectID:   project.ID(raw.ProjectID),
		TaskID:      task.ID(raw.TaskID),
		Kind:        kind,
		Actor:       actor,
		Changes:     changes,
		Review:      review,
		Snapshot: occurrence.Snapshot{
			Status:       status.ID(raw.Snapshot.Status),
			Labels:       labels,
			Properties:   props,
			HasParent:    raw.Snapshot.HasParent,
			PullRequests: github.PullRequestCounts(raw.Snapshot.PullRequests),
		},
		Depth: raw.Depth,
		At:    raw.At,
	}, nil
}

func compactJSON(raw json.RawMessage) (json.RawMessage, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
