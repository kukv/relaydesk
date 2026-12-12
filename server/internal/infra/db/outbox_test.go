package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// sampleOccurrence はプロパティの値と変更を持つ出来事を返す。時刻は JSON を通しても変わらないよう UTC の秒で持つ。
func sampleOccurrence(t *testing.T, ws workspace.ID) occurrence.Occurrence {
	t.Helper()
	text, err := property.Definition{Type: property.TypeText}.DecodeStored(json.RawMessage(`"本文"`))
	if err != nil {
		t.Fatal(err)
	}
	people, err := property.Definition{Type: property.TypePerson}.DecodeStored(json.RawMessage(`["` + uuid.NewString() + `"]`))
	if err != nil {
		t.Fatal(err)
	}
	num, err := property.Definition{Type: property.TypeNumber}.DecodeStored(json.RawMessage(`1.5`))
	if err != nil {
		t.Fatal(err)
	}
	return occurrence.Occurrence{
		ID:          occurrence.NewID(),
		WorkspaceID: ws,
		ProjectID:   project.NewID(),
		TaskID:      task.NewID(),
		Kind:        occurrence.KindTaskUpdated,
		Actor:       activity.ByPrincipal(principal.Principal{Kind: principal.KindUser, ID: uuid.New()}),
		Changes: []activity.Change{
			{Field: activity.FieldStatus, From: json.RawMessage(`"` + uuid.NewString() + `"`), To: json.RawMessage(`"` + uuid.NewString() + `"`)},
			{Field: activity.PropertyField(uuid.New()), From: json.RawMessage(`null`), To: json.RawMessage(`["a","b"]`)},
		},
		Snapshot: occurrence.Snapshot{
			Status:     status.NewID(),
			Labels:     []label.ID{label.NewID()},
			Properties: map[property.ID]property.Value{property.NewID(): text, property.NewID(): people, property.NewID(): num},
			HasParent:  true,
		},
		Depth: 2,
		At:    time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC),
	}
}

func unsent(t *testing.T, repo *db.OutboxRepository) []occurrence.Occurrence {
	t.Helper()
	msgs, err := repo.Unsent(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]occurrence.Occurrence, 0, len(msgs))
	for _, m := range msgs {
		o, err := db.DecodeOccurrence(m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if m.ID != o.ID {
			t.Errorf("message id = %v, payload id = %v", m.ID, o.ID)
		}
		out = append(out, o)
	}
	return out
}

func outboxCount(t *testing.T, gdb *gorm.DB) int64 {
	t.Helper()
	var n int64
	if err := gdb.Table("outbox").Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// 記録した出来事は記録した順に返り、送信済みにすると返らない。中身は JSON を通しても変わらない。
func TestOutbox_RecordUnsentMarkSent(t *testing.T) {
	ctx := context.Background()
	repo := db.NewOutboxRepository(dbtest.New(t))
	ws := workspace.NewID()
	list := []occurrence.Occurrence{sampleOccurrence(t, ws), sampleOccurrence(t, ws), sampleOccurrence(t, ws)}
	// ID の順(UUIDv7)ではなく記録の順(seq)で返ることを確かめるため、逆順に記録する。
	want := []occurrence.Occurrence{list[2], list[1], list[0]}
	for _, o := range want {
		if err := repo.Record(ctx, o); err != nil {
			t.Fatal(err)
		}
	}

	if got := unsent(t, repo); !reflect.DeepEqual(got, want) {
		t.Fatalf("unsent = %+v\nwant %+v", got, want)
	}
	if err := repo.MarkSent(ctx, []occurrence.ID{want[0].ID, want[2].ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := unsent(t, repo); !reflect.DeepEqual(got, want[1:2]) {
		t.Errorf("unsent after MarkSent = %+v, want %+v", got, want[1:2])
	}
}

// 消すのは、送信済みで before より前に送ったものだけ。
func TestOutbox_PurgeSent(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewOutboxRepository(gdb)
	ws := workspace.NewID()
	old, recent, pending := sampleOccurrence(t, ws), sampleOccurrence(t, ws), sampleOccurrence(t, ws)
	for _, o := range []occurrence.Occurrence{old, recent, pending} {
		if err := repo.Record(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if err := repo.MarkSent(ctx, []occurrence.ID{old.ID}, now.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkSent(ctx, []occurrence.ID{recent.ID}, now); err != nil {
		t.Fatal(err)
	}

	n, err := repo.PurgeSent(ctx, now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || outboxCount(t, gdb) != 2 {
		t.Errorf("purged = %d, remaining = %d, want 1 and 2", n, outboxCount(t, gdb))
	}
	if got := unsent(t, repo); len(got) != 1 || got[0].ID != pending.ID {
		t.Errorf("unsent = %+v, want only the pending one", got)
	}
}

// トランザクションの中で記録しても、ロールバックすれば残らない。
func TestOutbox_RollbackDiscards(t *testing.T) {
	gdb := dbtest.New(t)
	repo := db.NewOutboxRepository(gdb)
	errStop := errors.New("stop")
	err := db.Tx{DB: gdb}.InTx(context.Background(), func(ctx context.Context) error {
		if err := repo.Record(ctx, sampleOccurrence(t, workspace.NewID())); err != nil {
			return err
		}
		return errStop
	})
	if !errors.Is(err, errStop) {
		t.Fatalf("err = %v, want errStop", err)
	}
	if n := outboxCount(t, gdb); n != 0 {
		t.Errorf("outbox rows = %d, want 0", n)
	}
}

// 本文の変更は、変わったことだけを残して中身を落とす。10 万字の本文でも payload は 1MB を大きく下回る。
func TestOutbox_BodyChangeDropsText(t *testing.T) {
	ctx := context.Background()
	repo := db.NewOutboxRepository(dbtest.New(t))
	o := sampleOccurrence(t, workspace.NewID())
	big := strings.Repeat("<>&\n", 25000)
	from, err := json.Marshal(big)
	if err != nil {
		t.Fatal(err)
	}
	o.Changes = []activity.Change{{Field: activity.FieldBody, From: from, To: from}}
	if err := repo.Record(ctx, o); err != nil {
		t.Fatal(err)
	}

	msgs, err := repo.Unsent(ctx, 1)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("unsent = %v, %v", msgs, err)
	}
	if len(msgs[0].Payload) > 100*1024 {
		t.Errorf("payload = %d bytes, want well under 1MB", len(msgs[0].Payload))
	}
	got, err := db.DecodeOccurrence(msgs[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Changes) != 1 || got.Changes[0].Field != activity.FieldBody ||
		string(got.Changes[0].From) != "null" || string(got.Changes[0].To) != "null" {
		t.Errorf("changes = %+v, want one body change with null From/To", got.Changes)
	}
}
