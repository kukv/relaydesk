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
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app/outbox"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
)

// sampleOccurrence はプロパティの値と変更を持つ出来事を返す。時刻は JSON を通しても変わらないよう UTC の秒で持つ。
// text の値は、写し(occurrence.SnapshotOf)と同じくハッシュに置き換えて持つ。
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
			Properties: map[property.ID]property.Value{property.NewID(): text.Hashed(), property.NewID(): people, property.NewID(): num},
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

// compose.yml の nats と同じイメージ。
const natsImage = "nats:2.15.3-alpine@sha256:558394a23dd3c36f2d3a64b51865fd09908010e80a542cea5e75c2af543ed62a"

// openOccurrenceStream は実 NATS(JetStream)を起動して、出来事のストリームを開く。
func openOccurrenceStream(ctx context.Context, t *testing.T) *eventbus.OccurrenceStream {
	t.Helper()
	ctr, err := tcnats.Run(ctx, natsImage, testcontainers.WithCmd("-DV", "-js"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := eventbus.OpenOccurrenceStream(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	return stream
}

// consumeOne はストリームから出来事を 1 件受け取って返す。
func consumeOne(ctx context.Context, t *testing.T, stream *eventbus.OccurrenceStream) occurrence.Occurrence {
	t.Helper()
	got := make(chan occurrence.Occurrence, 1)
	cctx, ccancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- stream.Consume(cctx, func(_ context.Context, d eventbus.Delivery) error {
			o, err := db.DecodeOccurrence(d.Payload)
			if err != nil {
				return err
			}
			got <- o
			return nil
		})
	}()
	var o occurrence.Occurrence
	select {
	case o = <-got:
	case <-ctx.Done():
		t.Fatal("出来事が届かない")
	}
	ccancel()
	if err := <-done; err != nil {
		t.Fatalf("Consume: %v", err)
	}
	return o
}

// 監査の再現: U+0001 × 2000 字の text プロパティ 100 件を持つタスクの出来事(100 件とも書き換えた変更)も、写しの
// text の値をハッシュにし、変更の中身の値を落とすので 1MiB に届かず、普通に送られる。payload に生の文字は入らない。
func TestRelay_ManyLongTextPropertiesAreSent(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB と実 NATS を使う")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	repo := db.NewOutboxRepository(dbtest.New(t))
	stream := openOccurrenceStream(ctx, t)

	long := func(r string) property.Value {
		raw, err := json.Marshal(strings.Repeat(r, 2000))
		if err != nil {
			t.Fatal(err)
		}
		v, err := property.Definition{Type: property.TypeText}.ParseValue(raw, nil, property.Value{}, false)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := task.Task{
		ID: task.NewID(), WorkspaceID: workspace.NewID(), ProjectID: project.NewID(), StatusID: status.NewID(),
		Properties: map[property.ID]property.Value{},
	}
	after := before
	after.Properties = map[property.ID]property.Value{}
	for range 100 {
		id := property.NewID()
		before.Properties[id] = long("\x02")
		after.Properties[id] = long("\x01")
	}
	by := activity.ByPrincipal(principal.Principal{Kind: principal.KindUser, ID: uuid.New()})
	changes := occurrence.WithoutTextValues(task.Diff(before, after), before, after)
	o := occurrence.New(occurrence.KindTaskUpdated, after, github.PullRequestCounts{}, by, changes, time.Now())
	if err := repo.Record(ctx, o); err != nil {
		t.Fatal(err)
	}

	msgs, err := repo.Unsent(ctx, 1)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("unsent = %v, %v", msgs, err)
	}
	t.Logf("payload = %d bytes", len(msgs[0].Payload))
	if len(msgs[0].Payload) >= 1<<20 {
		t.Fatalf("payload = %d bytes, want under 1MiB", len(msgs[0].Payload))
	}
	for _, c := range []string{`\u0001`, `\u0002`} {
		if strings.Contains(string(msgs[0].Payload), c) {
			t.Errorf("payload contains the raw text (%s)", c)
		}
	}
	if n, err := outbox.NewRelay(repo, stream, time.Now).Flush(ctx); err != nil || n != 1 {
		t.Fatalf("Flush = %d, %v; want 1, nil", n, err)
	}
	got := consumeOne(ctx, t, stream)
	if got.ID != o.ID || len(got.Changes) != 100 || len(got.Snapshot.Properties) != 100 {
		t.Errorf("delivered = %v with %d changes and %d properties, want %v with 100 and 100",
			got.ID, len(got.Changes), len(got.Snapshot.Properties), o.ID)
	}
}

// NATS の上限(1MiB)を超える出来事が送信箱の先頭にあっても、中継はそれを飛ばして後ろの出来事を送る。text・url の
// 値はハッシュにするので、入力の検証を通る値では 1MiB に届きにくいが、プロパティ定義の数に上限が無いので、超える行を
// 送信箱へ直接置いて確かめる。
func TestRelay_OversizeOccurrenceDoesNotBlock(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB と実 NATS を使う")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	gdb := dbtest.New(t)
	repo := db.NewOutboxRepository(gdb)
	stream := openOccurrenceStream(ctx, t)

	big := sampleOccurrence(t, workspace.NewID())
	ws := workspace.NewID()
	rest := []occurrence.Occurrence{sampleOccurrence(t, ws), sampleOccurrence(t, ws), sampleOccurrence(t, ws)}
	for _, o := range append([]occurrence.Occurrence{big}, rest...) {
		if err := repo.Record(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	// 書いた順(seq)のまま、先頭の行の payload だけを 1MiB を超える大きさにする(読むときは知らない項目を無視する)。
	err := gdb.Exec(`UPDATE outbox SET payload = jsonb_set(payload, '{pad}', to_jsonb(repeat('x', ?))) WHERE id = ?`,
		1<<20, uuid.UUID(big.ID)).Error
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.Unsent(ctx, 1)
	if err != nil || len(head) != 1 || head[0].ID != big.ID {
		t.Fatalf("head = %v, %v; want the oversize occurrence", head, err)
	}
	if len(head[0].Payload) <= 1<<20 {
		t.Fatalf("payload = %d bytes; the test needs more than 1MiB", len(head[0].Payload))
	}

	n, err := outbox.NewRelay(repo, stream, time.Now).Flush(ctx)
	if err != nil || n != 4 {
		t.Fatalf("Flush = %d, %v; want 4, nil", n, err)
	}
	if left := unsent(t, repo); len(left) != 0 {
		t.Fatalf("unsent = %d; want 0", len(left))
	}

	got := make(chan occurrence.ID, len(rest))
	cctx, ccancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- stream.Consume(cctx, func(_ context.Context, d eventbus.Delivery) error {
			o, err := db.DecodeOccurrence(d.Payload)
			if err != nil {
				return err
			}
			got <- o.ID
			return nil
		})
	}()
	for i, want := range rest {
		select {
		case id := <-got:
			if id != want.ID {
				t.Fatalf("%d 件目 = %v, want %v", i, id, want.ID)
			}
		case <-ctx.Done():
			t.Fatalf("%d 件目が届かない", i)
		}
	}
	ccancel()
	if err := <-done; err != nil {
		t.Fatalf("Consume: %v", err)
	}
}

// PR の出来事の種類・レビューの結果・写しの PR の数は、送信箱を通しても変わらない。
func TestOccurrenceJSON_PullRequestRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo := db.NewOutboxRepository(dbtest.New(t))
	o := sampleOccurrence(t, workspace.NewID())
	o.Kind, o.Review, o.Actor, o.Changes, o.Depth = occurrence.KindPullRequestReviewed, occurrence.ReviewChangesRequested, activity.ByGitHub(), []activity.Change{}, 0
	o.Snapshot.PullRequests = github.PullRequestCounts{Open: 1, Draft: 2, Merged: 3, Closed: 4}
	merged := sampleOccurrence(t, o.WorkspaceID)
	merged.Kind, merged.Snapshot.PullRequests = occurrence.KindPullRequestMerged, github.PullRequestCounts{Merged: 2}
	for _, x := range []occurrence.Occurrence{o, merged} {
		if err := repo.Record(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	if got := unsent(t, repo); !reflect.DeepEqual(got, []occurrence.Occurrence{o, merged}) {
		t.Errorf("unsent = %+v\nwant %+v", got, []occurrence.Occurrence{o, merged})
	}
}

// 2-A の形の payload(review・pullRequests が無い)は、レビューなし・PR 0 件として読める。知らないレビューの結果は壊れた
// payload。
func TestDecodeOccurrence_WithoutPullRequests(t *testing.T) {
	ws, pid, tid, st := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	raw := `{"id":"` + uuid.NewString() + `","workspaceId":"` + ws.String() + `","projectId":"` + pid.String() +
		`","taskId":"` + tid.String() + `","kind":"comment_added","actor":{"kind":"user","principal":{"kind":"user","id":"` +
		uuid.NewString() + `"}},"changes":[],"snapshot":{"status":"` + st.String() +
		`","labels":[],"properties":{},"hasParent":false},"depth":0,"at":"2026-12-12T09:30:00Z"}`
	o, err := db.DecodeOccurrence([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if o.Review != "" || o.Snapshot.PullRequests != (github.PullRequestCounts{}) || o.Snapshot.Status != status.ID(st) {
		t.Errorf("occurrence = %+v", o)
	}
	bad := strings.Replace(raw, `"depth":0`, `"depth":0,"review":"commented"`, 1)
	if _, err := db.DecodeOccurrence([]byte(bad)); err == nil {
		t.Error("unknown review decoded without error")
	}
}

// textCase は text・url の条件の確かめに使う定義と値(text・url・空の text・値の無い url)。
type textCase struct {
	text, link, blank, none property.Definition
	textRaw, linkRaw        string
}

func newTextCase() textCase {
	def := func(typ property.Type) property.Definition {
		return property.Definition{ID: property.NewID(), Type: typ}
	}
	return textCase{
		text: def(property.TypeText), link: def(property.TypeURL), blank: def(property.TypeText), none: def(property.TypeURL),
		textRaw: "メモ\u0001<>&\"", linkRaw: "https://example.com/a?b=c&d=<e>",
	}
}

func (c textCase) defs() map[property.ID]property.Definition {
	return map[property.ID]property.Definition{c.text.ID: c.text, c.link.ID: c.link, c.blank.ID: c.blank, c.none.ID: c.none}
}

// check は写し s で、text・url の eq・neq・empty・not_empty が生の値で判定したときと同じに当たるかを確かめる。
func (c textCase) check(t *testing.T, s occurrence.Snapshot) {
	t.Helper()
	cond := func(d property.Definition, op rule.Operator, v string, has bool) rule.Condition {
		r := rule.Condition{Kind: rule.ConditionProperty, Op: op, Property: d.ID}
		if has {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			r.Value = b
		}
		return r
	}
	tests := []struct {
		name string
		c    rule.Condition
		want bool
	}{
		{"text eq", cond(c.text, rule.OpEq, c.textRaw, true), true},
		{"text eq(違う値)", cond(c.text, rule.OpEq, "メモ", true), false},
		{"text neq", cond(c.text, rule.OpNeq, "メモ", true), true},
		{"text neq(同じ値)", cond(c.text, rule.OpNeq, c.textRaw, true), false},
		{"text empty", cond(c.text, rule.OpEmpty, "", false), false},
		{"text not_empty", cond(c.text, rule.OpNotEmpty, "", false), true},
		{"空の text eq 空", cond(c.blank, rule.OpEq, "", true), false},
		{"空の text empty", cond(c.blank, rule.OpEmpty, "", false), true},
		{"空の text not_empty", cond(c.blank, rule.OpNotEmpty, "", false), false},
		{"url eq", cond(c.link, rule.OpEq, c.linkRaw, true), true},
		{"url eq(違う値)", cond(c.link, rule.OpEq, "https://example.com/a", true), false},
		{"url neq", cond(c.link, rule.OpNeq, "https://example.com/a", true), true},
		{"url empty", cond(c.link, rule.OpEmpty, "", false), false},
		{"url not_empty", cond(c.link, rule.OpNotEmpty, "", false), true},
		{"値の無い url empty", cond(c.none, rule.OpEmpty, "", false), true},
		{"値の無い url eq", cond(c.none, rule.OpEq, c.linkRaw, true), false},
		{"値の無い url neq", cond(c.none, rule.OpNeq, c.linkRaw, true), true},
	}
	for _, tt := range tests {
		if got := tt.c.Holds(s, nil, c.defs()); got != tt.want {
			t.Errorf("%s: Holds = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// 写し(text・url はハッシュ)を送信箱に書いて読み戻しても、text・url の条件は生の値のときと同じに当たる。payload に
// 生の文字の値は入らない。
func TestOutbox_HashedTextPropertiesHold(t *testing.T) {
	ctx := context.Background()
	repo := db.NewOutboxRepository(dbtest.New(t))
	c := newTextCase()
	value := func(d property.Definition, raw string) property.Value {
		b, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		v, err := d.DecodeStored(b)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tk := task.Task{
		ID: task.NewID(), WorkspaceID: workspace.NewID(), ProjectID: project.NewID(), StatusID: status.NewID(),
		Properties: map[property.ID]property.Value{
			c.text.ID: value(c.text, c.textRaw), c.link.ID: value(c.link, c.linkRaw), c.blank.ID: value(c.blank, ""),
		},
	}
	c.check(t, occurrence.Snapshot{Properties: tk.Properties})
	by := activity.ByPrincipal(principal.Principal{Kind: principal.KindUser, ID: uuid.New()})
	if err := repo.Record(ctx, occurrence.New(occurrence.KindTaskCreated, tk, github.PullRequestCounts{}, by, nil, time.Now())); err != nil {
		t.Fatal(err)
	}

	msgs, err := repo.Unsent(ctx, 1)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("unsent = %v, %v", msgs, err)
	}
	for _, raw := range []string{"メモ", "example.com"} {
		if strings.Contains(string(msgs[0].Payload), raw) {
			t.Errorf("payload contains the raw value %q: %s", raw, msgs[0].Payload)
		}
	}
	o, err := db.DecodeOccurrence(msgs[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	for id, v := range o.Snapshot.Properties {
		if !v.IsHashed() {
			t.Errorf("property %v is not hashed after the round trip", id)
		}
	}
	c.check(t, o.Snapshot)
}

// ハッシュにする前に書いた payload(text・url の値が生のまま)も読め、text・url の条件は同じに当たる。ハッシュの印が
// 付いているのにハッシュの形でない値は壊れた payload。
func TestDecodeOccurrence_RawTextProperties(t *testing.T) {
	c := newTextCase()
	str := func(s string) string {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	raw := `{"id":"` + uuid.NewString() + `","workspaceId":"` + uuid.NewString() + `","projectId":"` + uuid.NewString() +
		`","taskId":"` + uuid.NewString() + `","kind":"task_created","actor":{"kind":"user","principal":{"kind":"user","id":"` +
		uuid.NewString() + `"}},"changes":[],"snapshot":{"status":"` + uuid.NewString() + `","labels":[],"properties":{` +
		`"` + c.text.ID.String() + `":{"type":"text","value":` + str(c.textRaw) + `},` +
		`"` + c.link.ID.String() + `":{"type":"url","value":` + str(c.linkRaw) + `},` +
		`"` + c.blank.ID.String() + `":{"type":"text","value":""}` +
		`},"hasParent":false,"pullRequests":{"open":0,"draft":0,"merged":0,"closed":0}},"depth":0,"at":"2026-12-12T09:30:00Z"}`
	o, err := db.DecodeOccurrence([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if v := o.Snapshot.Properties[c.text.ID]; v.IsHashed() {
		t.Errorf("raw text decoded as hashed: %s", v.JSON())
	}
	c.check(t, o.Snapshot)

	bad := strings.Replace(raw, `{"type":"text","value":""}`, `{"type":"text","value":"メモ","hashed":true}`, 1)
	if _, err := db.DecodeOccurrence([]byte(bad)); err == nil {
		t.Error("malformed hashed value decoded without error")
	}
}
