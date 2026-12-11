package attachmenttest

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
)

// Storage は appattachment.Storage のインメモリ実装。置いた中身と、これまでに置いたキーと、PresignGet に渡された
// inline を記録する。
type Storage struct {
	mu      sync.Mutex
	objects map[attachment.ObjectKey][]byte
	written []attachment.ObjectKey
	inline  map[attachment.ObjectKey]bool
}

var _ appattachment.Storage = (*Storage)(nil)

func NewStorage() *Storage {
	return &Storage{objects: map[attachment.ObjectKey][]byte{}, inline: map[attachment.ObjectKey]bool{}}
}

func (s *Storage) Put(_ context.Context, key attachment.ObjectKey, r io.ReadSeeker, _ attachment.Size, _ attachment.ContentType) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = b
	s.written = append(s.written, key)
	return nil
}

func (s *Storage) Delete(_ context.Context, key attachment.ObjectKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

func (s *Storage) PresignGet(_ context.Context, key attachment.ObjectKey, _ attachment.FileName, inline bool) (appattachment.DownloadURL, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inline[key] = inline
	return appattachment.DownloadURL{URL: "https://storage.test/" + key.String(), ExpiresAt: time.Now().Add(5 * time.Minute)}, nil
}

// Keys は置いてあるオブジェクトのキーを辞書順に返す。
func (s *Storage) Keys() []attachment.ObjectKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]attachment.ObjectKey, 0, len(s.objects))
	for k := range s.objects {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b attachment.ObjectKey) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// Has は key のオブジェクトが置いてあるかを返す。
func (s *Storage) Has(key attachment.ObjectKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.objects[key]
	return ok
}

// Inline は key の最後の PresignGet に渡された inline を返す。呼ばれていなければ ok が false。
func (s *Storage) Inline(key attachment.ObjectKey) (inline, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inline, ok = s.inline[key]
	return inline, ok
}

// Written はこれまでに Put したキーを、消したものも含めて置いた順に返す。
func (s *Storage) Written() []attachment.ObjectKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.written)
}
