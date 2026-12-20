package occurrence_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// 写しは、ステータス・ラベル(ID 昇順)・プロパティ・親の有無を写し、元のタスクとスライス・map を共有しない。
// text・url のプロパティの値はハッシュに置き換え、ほかの型の値はそのまま写す。
func TestSnapshotOf(t *testing.T) {
	lo := label.ID(uuid.MustParse("00000000-0000-7000-8000-000000000001"))
	hi := label.ID(uuid.MustParse("00000000-0000-7000-8000-000000000002"))
	pid := property.NewID()
	val, err := property.Definition{Type: property.TypeText}.DecodeStored(json.RawMessage(`"値"`))
	if err != nil {
		t.Fatal(err)
	}
	uid := property.NewID()
	link, err := property.Definition{Type: property.TypeURL}.DecodeStored(json.RawMessage(`"https://example.com/a"`))
	if err != nil {
		t.Fatal(err)
	}
	nid := property.NewID()
	num, err := property.Definition{Type: property.TypeNumber}.DecodeStored(json.RawMessage(`5`))
	if err != nil {
		t.Fatal(err)
	}
	tk := task.Task{
		StatusID:   status.NewID(),
		Labels:     []label.ID{hi, lo},
		Properties: map[property.ID]property.Value{pid: val, uid: link, nid: num},
		HasParent:  true,
	}

	got := occurrence.SnapshotOf(tk)

	want := occurrence.Snapshot{
		Status:     tk.StatusID,
		Labels:     []label.ID{lo, hi},
		Properties: map[property.ID]property.Value{pid: val.Hashed(), uid: link.Hashed(), nid: num},
		HasParent:  true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SnapshotOf = %+v, want %+v", got, want)
	}
	if tk.Labels[0] != hi {
		t.Errorf("task labels were reordered: %v", tk.Labels)
	}
	delete(got.Properties, pid)
	if _, ok := tk.Properties[pid]; !ok {
		t.Error("snapshot shares the properties map with the task")
	}
}

// 出来事の変更の中身では、text・url のプロパティの変更の前後の値を null にする(値を消した変更も、前のタスクの型で
// 決める)。ほかの項目・型の値はそのまま。渡した変更は書き換えない。
func TestWithoutTextValues(t *testing.T) {
	text := func(raw string) property.Value {
		v, err := property.Definition{Type: property.TypeText}.DecodeStored(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	link, err := property.Definition{Type: property.TypeURL}.DecodeStored(json.RawMessage(`"https://example.com/a"`))
	if err != nil {
		t.Fatal(err)
	}
	num, err := property.Definition{Type: property.TypeNumber}.DecodeStored(json.RawMessage(`5`))
	if err != nil {
		t.Fatal(err)
	}
	changed, cleared, added, number := property.NewID(), property.NewID(), property.NewID(), property.NewID()
	before := task.Task{Properties: map[property.ID]property.Value{changed: text(`"前"`), cleared: text(`"消す"`), number: num}}
	after := task.Task{Properties: map[property.ID]property.Value{changed: text(`"後"`), added: link}}
	changes := task.Diff(before, after)

	got := occurrence.WithoutTextValues(changes, before, after)

	null := json.RawMessage(`null`)
	if len(got) != len(changes) {
		t.Fatalf("changes = %+v, want %d entries", got, len(changes))
	}
	for i, c := range got {
		if c.Field != changes[i].Field {
			t.Fatalf("field %d = %s, want %s", i, c.Field, changes[i].Field)
		}
		wantNull := c.Field != activity.PropertyField(uuid.UUID(number))
		if wantNull && (string(c.From) != string(null) || string(c.To) != string(null)) {
			t.Errorf("%s = %s → %s, want null → null", c.Field, c.From, c.To)
		}
		if !wantNull && (string(c.From) != `5` || string(c.To) != string(null)) {
			t.Errorf("number change = %s → %s, want 5 → null", c.From, c.To)
		}
	}
	if string(changes[0].To) == string(null) {
		t.Error("WithoutTextValues rewrote the given changes")
	}
	title := []activity.Change{{Field: activity.FieldTitle, From: json.RawMessage(`"a"`), To: json.RawMessage(`"b"`)}}
	if got := occurrence.WithoutTextValues(title, before, after); string(got[0].From) != `"a"` || string(got[0].To) != `"b"` {
		t.Errorf("title change = %+v", got[0])
	}
}

func TestOccurrence_Changed(t *testing.T) {
	o := occurrence.Occurrence{Changes: []activity.Change{
		{Field: activity.FieldTitle, From: json.RawMessage(`"a"`), To: json.RawMessage(`"b"`)},
		{Field: activity.FieldStatus, From: json.RawMessage(`"x"`), To: json.RawMessage(`"y"`)},
	}}
	c, ok := o.Changed(activity.FieldStatus)
	if !ok || string(c.To) != `"y"` {
		t.Errorf("Changed(status) = %+v, %v", c, ok)
	}
	if _, ok := o.Changed(activity.FieldLabels); ok {
		t.Error("Changed(labels) = true, want false")
	}
}

// 段数 1 以上の出来事は、ルールが起こした変更の古い出来事。
func TestOccurrence_FromRule(t *testing.T) {
	if (occurrence.Occurrence{Depth: 0}).FromRule() {
		t.Error("depth 0 is from a rule")
	}
	if !(occurrence.Occurrence{Depth: 1}).FromRule() {
		t.Error("depth 1 is not from a rule")
	}
}

// 出来事は人・エージェント・GitHub 連携の変更で作り、ルールが起こした変更では作らない。
func TestRecords(t *testing.T) {
	agent, _ := activity.ByAgent(principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}, principal.Principal{Kind: principal.KindUser, ID: uuid.New()})
	for _, a := range []activity.Actor{activity.ByPrincipal(principal.Principal{Kind: principal.KindUser, ID: uuid.New()}), agent, activity.ByGitHub()} {
		if !occurrence.Records(a) {
			t.Errorf("Records(%+v) = false, want true", a)
		}
	}
	if occurrence.Records(activity.ByRule(uuid.New())) {
		t.Error("Records(rule) = true, want false")
	}
}

func TestParseKind(t *testing.T) {
	for _, k := range []occurrence.Kind{
		occurrence.KindTaskCreated, occurrence.KindTaskUpdated, occurrence.KindCommentAdded,
		occurrence.KindPullRequestOpened, occurrence.KindPullRequestMerged, occurrence.KindPullRequestClosed, occurrence.KindPullRequestReviewed,
	} {
		if got, err := occurrence.ParseKind(string(k)); err != nil || got != k {
			t.Errorf("ParseKind(%q) = %q, %v", k, got, err)
		}
	}
	if _, err := occurrence.ParseKind("task_moved"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

// PR の出来事は GitHub 連携の行為者・段数 0・変更なしで、写しに紐づいた PR の数を持つ。
func TestNewPullRequest(t *testing.T) {
	tk := task.Task{ID: task.NewID(), StatusID: status.NewID()}
	prs := github.PullRequestCounts{Open: 1, Merged: 2}
	at := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	o := occurrence.NewPullRequest(occurrence.KindPullRequestReviewed, tk, occurrence.ReviewApproved, prs, at)

	if o.Actor != activity.ByGitHub() || o.Depth != 0 || len(o.Changes) != 0 || o.Changes == nil {
		t.Errorf("occurrence = %+v", o)
	}
	if o.Kind != occurrence.KindPullRequestReviewed || o.Review != occurrence.ReviewApproved || o.TaskID != tk.ID || !o.At.Equal(at) {
		t.Errorf("occurrence = %+v", o)
	}
	if o.Snapshot.PullRequests != prs || o.Snapshot.Status != tk.StatusID {
		t.Errorf("snapshot = %+v", o.Snapshot)
	}
}

func TestParseReview(t *testing.T) {
	for _, r := range []occurrence.Review{occurrence.ReviewApproved, occurrence.ReviewChangesRequested} {
		if got, err := occurrence.ParseReview(string(r)); err != nil || got != r {
			t.Errorf("ParseReview(%q) = %q, %v", r, got, err)
		}
	}
	if _, err := occurrence.ParseReview("commented"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}
