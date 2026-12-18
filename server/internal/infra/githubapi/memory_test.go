package githubapi_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
)

// longBodiesServer は、本文が 65,536 文字の絵文字(256 KiB)の項目を 3 ページ返す偽の GitHub。1 ページの件数は要求の
// per_page に従う。項目はレビュー・コメント・プルリクエストのどれとしても読める欄を持つ。サーバ側のメモリが測定に
// 混ざらないよう、本文は小さい塊で書き出す。
func longBodiesServer(t *testing.T) *httptest.Server {
	t.Helper()
	chunk := strings.Repeat("😀", 1<<10)
	var srv *httptest.Server
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		size, err := strconv.Atoi(q.Get("per_page"))
		if err != nil {
			t.Errorf("per_page = %q", q.Get("per_page"))
			return
		}
		page := 1
		if q.Has("page") {
			page, _ = strconv.Atoi(q.Get("page"))
		}
		state := "APPROVED"
		if strings.HasSuffix(r.URL.Path, "/pulls") {
			state = "open"
		}
		if page < 3 {
			q.Set("page", strconv.Itoa(page+1))
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?%s>; rel="next"`, srv.URL, r.URL.Path, q.Encode()))
		}
		for i := range size {
			sep := ","
			if i == 0 {
				sep = "["
			}
			_, _ = fmt.Fprintf(w, `%s{"id":%d,"number":%d,"state":%q,"user":{"id":1,"login":"x"},"submitted_at":"2026-12-12T09:00:00Z","diff_hunk":"@@ -1 +1 @@","body":"`,
				sep, (page-1)*size+i+1, i+1, state)
			for range 64 {
				_, _ = io.WriteString(w, chunk)
			}
			_, _ = io.WriteString(w, `"}`)
		}
		_, _ = io.WriteString(w, "]")
	})
	return srv
}

// peakHeap は fn の間のヒープの増分の最大を返す。ごみを早く集めさせ、fn が持ち続ける分に近い値にする。
func peakHeap(fn func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	runtime.GC()
	before := heap()
	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		highest := before
		for {
			highest = max(highest, heap())
			select {
			case <-stop:
				peak <- highest
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	fn()
	close(stop)
	return <-peak - before
}

// 公開リポジトリの PR には誰でも長い本文をいくつでも付けられる。読む量に比例してメモリを使うと worker・agent が強制終了し、
// 同じものを読み直して繰り返す。1 ページの本文だけで 25 MiB(プルリクエストは 12.5 MiB)ある。
func TestClient_LongBodiesDoNotPileUpInMemory(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit uint64
		read  func(*testing.T, *githubapi.Client) error
	}{
		{"Reviews", 8 << 20, func(t *testing.T, c *githubapi.Client) error {
			got, err := c.Reviews(t.Context(), 9, github.Repository{ID: 1, FullName: "o/r"}, 5)
			if err == nil && len(got) != 300 {
				t.Errorf("reviews = %d, want 300", len(got))
			}
			return err
		}},
		{"FindLinkComment", 8 << 20, func(t *testing.T, c *githubapi.Client) error {
			if _, err := c.FindLinkComment(t.Context(), 9, "o/r", 5); !errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("want ErrNotFound, got %w", err)
			}
			return nil
		}},
		// 本文はタスクのキーを探すのに要るので、50 件の本文(12.5 MiB)は持つ。
		{"RecentPullRequests", 20 << 20, func(t *testing.T, c *githubapi.Client) error {
			got, err := c.RecentPullRequests(t.Context(), 9, github.Repository{ID: 1, FullName: "o/r"})
			if err == nil && len(got) != 50 {
				t.Errorf("pull requests = %d, want 50", len(got))
			}
			return err
		}},
		{"ReviewDetails", 8 << 20, func(t *testing.T, c *githubapi.Client) error {
			got, _, err := c.ReviewDetails(t.Context(), 9, "o/r", 5, 100, 2000, writers(1))
			if err == nil && len(got) != 100 {
				t.Errorf("reviews = %d, want 100", len(got))
			}
			return err
		}},
		{"ReviewComments", 8 << 20, func(t *testing.T, c *githubapi.Client) error {
			got, _, err := c.ReviewComments(t.Context(), 9, "o/r", 5, 100, 2000, writers(1))
			if err == nil && len(got) != 100 {
				t.Errorf("comments = %d, want 100", len(got))
			}
			return err
		}},
		// 誰も通さないと、新しい 100 件で止まらずに全ページ読む。
		{"ReviewDetails withheld", 8 << 20, func(t *testing.T, c *githubapi.Client) error {
			got, withheld, err := c.ReviewDetails(t.Context(), 9, "o/r", 5, 100, 2000, github.Reviewers{})
			if err == nil && (len(got) != 0 || withheld != 300) {
				t.Errorf("reviews = %d, withheld = %d, want 0, 300", len(got), withheld)
			}
			return err
		}},
		{"ReviewComments withheld", 8 << 20, func(t *testing.T, c *githubapi.Client) error {
			got, withheld, err := c.ReviewComments(t.Context(), 9, "o/r", 5, 100, 2000, github.Reviewers{})
			if err == nil && (len(got) != 0 || withheld != 300) {
				t.Errorf("comments = %d, withheld = %d, want 0, 300", len(got), withheld)
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := longBodiesServer(t)
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })
			var err error
			peak := peakHeap(func() { err = tc.read(t, c) })
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("peak heap = %d KiB", peak>>10)
			if peak > tc.limit {
				t.Errorf("peak heap = %d KiB, want at most %d KiB", peak>>10, tc.limit>>10)
			}
		})
	}
}
