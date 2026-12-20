package outbox_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/outbox"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
)

// fakeStore は未送信の行を先頭から返し、MarkSent された行を取り除くフェイク。
type fakeStore struct {
	unsent []outbox.Message
	marked []occurrence.ID
	limits []int
}

func (s *fakeStore) Unsent(_ context.Context, limit int) ([]outbox.Message, error) {
	s.limits = append(s.limits, limit)
	n := min(limit, len(s.unsent))
	return append([]outbox.Message(nil), s.unsent[:n]...), nil
}

func (s *fakeStore) MarkSent(ctx context.Context, ids []occurrence.ID, _ time.Time) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.marked = append(s.marked, ids...)
	done := make(map[occurrence.ID]bool, len(ids))
	for _, id := range ids {
		done[id] = true
	}
	rest := s.unsent[:0:0]
	for _, m := range s.unsent {
		if !done[m.ID] {
			rest = append(rest, m)
		}
	}
	s.unsent = rest
	return nil
}

func (s *fakeStore) PurgeSent(context.Context, time.Time) (int64, error) { return 0, nil }

// fakeSender は送った順を覚え、failAt 番目(1 始まり、0 なら失敗しない)で失敗する。
// errs にある ID は、その ID を送るたびにそのエラーで失敗する。
type fakeSender struct {
	sent   []uuid.UUID
	failAt int
	errs   map[uuid.UUID]error
}

func (s *fakeSender) Publish(_ context.Context, id uuid.UUID, _ []byte) error {
	if err := s.errs[id]; err != nil {
		return err
	}
	if s.failAt != 0 && len(s.sent)+1 == s.failAt {
		return errors.New("publish failed")
	}
	s.sent = append(s.sent, id)
	return nil
}

func messages(n int) []outbox.Message {
	out := make([]outbox.Message, n)
	for i := range out {
		out[i] = outbox.Message{ID: occurrence.ID(uuid.New()), Payload: []byte(`{}`)}
	}
	return out
}

func TestRelay_FlushSendsInOrderAndMarks(t *testing.T) {
	store := &fakeStore{unsent: messages(3)}
	want := append([]outbox.Message(nil), store.unsent...)
	sender := &fakeSender{}

	n, err := outbox.NewRelay(store, sender, time.Now).Flush(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("Flush = %d, %v; want 3, nil", n, err)
	}
	for i, m := range want {
		if sender.sent[i] != uuid.UUID(m.ID) || store.marked[i] != m.ID {
			t.Fatalf("index %d: sent/marked out of order", i)
		}
	}
	if len(sender.sent) != 3 || len(store.marked) != 3 {
		t.Fatalf("sent %d, marked %d; want 3, 3", len(sender.sent), len(store.marked))
	}
}

func TestRelay_FlushStopsAtFailure(t *testing.T) {
	store := &fakeStore{unsent: messages(3)}
	first := store.unsent[0].ID
	sender := &fakeSender{failAt: 2}

	n, err := outbox.NewRelay(store, sender, time.Now).Flush(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	if n != 1 || len(store.marked) != 1 || store.marked[0] != first {
		t.Fatalf("n = %d, marked = %v; want only the first", n, store.marked)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("sent %d; want 1 (stop at failure)", len(sender.sent))
	}
}

// 恒久的に送れない行は飛ばして送信済みにし、後ろの行を送り続ける。
func TestRelay_SkipsUnsendable(t *testing.T) {
	store := &fakeStore{unsent: messages(3)}
	a, b, c := store.unsent[0].ID, store.unsent[1].ID, store.unsent[2].ID
	sender := &fakeSender{errs: map[uuid.UUID]error{
		uuid.UUID(b): fmt.Errorf("%w: too large", outbox.ErrUnsendable),
	}}

	n, err := outbox.NewRelay(store, sender, time.Now).Flush(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("Flush = %d, %v; want 3, nil", n, err)
	}
	if !reflect.DeepEqual(store.marked, []occurrence.ID{a, b, c}) {
		t.Fatalf("marked = %v; want A, B, C", store.marked)
	}
	if !reflect.DeepEqual(sender.sent, []uuid.UUID{uuid.UUID(a), uuid.UUID(c)}) {
		t.Fatalf("sent = %v; want A, C", sender.sent)
	}
}

// 送れない行が最後でも、Flush はエラーを返さない。
func TestRelay_SkipsUnsendableAtTail(t *testing.T) {
	store := &fakeStore{unsent: messages(2)}
	last := store.unsent[1].ID
	sender := &fakeSender{errs: map[uuid.UUID]error{
		uuid.UUID(last): fmt.Errorf("%w: too large", outbox.ErrUnsendable),
	}}

	n, err := outbox.NewRelay(store, sender, time.Now).Flush(context.Background())
	if err != nil || n != 2 || len(store.marked) != 2 || len(store.unsent) != 0 {
		t.Fatalf("Flush = %d, %v, marked %d, unsent %d; want 2, nil, 2, 0", n, err, len(store.marked), len(store.unsent))
	}
}

// 一時的な失敗では、今までどおりそこで止め、前の行だけを送信済みにする。
func TestRelay_TransientErrorStillStops(t *testing.T) {
	store := &fakeStore{unsent: messages(3)}
	a, b := store.unsent[0].ID, store.unsent[1].ID
	transient := errors.New("connection lost")
	sender := &fakeSender{errs: map[uuid.UUID]error{uuid.UUID(b): transient}}

	n, err := outbox.NewRelay(store, sender, time.Now).Flush(context.Background())
	if !errors.Is(err, transient) {
		t.Fatalf("err = %v; want %v", err, transient)
	}
	if n != 1 || !reflect.DeepEqual(store.marked, []occurrence.ID{a}) {
		t.Fatalf("n = %d, marked = %v; want only A", n, store.marked)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("sent %d; want 1 (stop at failure)", len(sender.sent))
	}
}

func TestRelay_FlushPaginates(t *testing.T) {
	store := &fakeStore{unsent: messages(250)}
	sender := &fakeSender{}

	n, err := outbox.NewRelay(store, sender, time.Now).Flush(context.Background())
	if err != nil || n != 250 {
		t.Fatalf("Flush = %d, %v; want 250, nil", n, err)
	}
	// 100 件・100 件・50 件で 3 回、最後に空を確かめる 1 回。
	if len(store.limits) != 4 {
		t.Fatalf("Unsent called %d times; want 4", len(store.limits))
	}
	for _, l := range store.limits {
		if l != 100 {
			t.Fatalf("limit = %d; want 100", l)
		}
	}
}

// 送った後に ctx が取り消されても、送れた分は送信済みにする。
func TestRelay_FlushMarksAfterCancel(t *testing.T) {
	store := &fakeStore{unsent: messages(2)}
	ctx, cancel := context.WithCancel(context.Background())
	sender := &cancelingSender{cancel: cancel}

	n, err := outbox.NewRelay(store, sender, time.Now).Flush(ctx)
	if err != nil || n != 2 || len(store.marked) != 2 {
		t.Fatalf("Flush = %d, %v, marked %d; want 2, nil, 2", n, err, len(store.marked))
	}
}

type cancelingSender struct{ cancel func() }

func (s *cancelingSender) Publish(context.Context, uuid.UUID, []byte) error {
	s.cancel()
	return nil
}
