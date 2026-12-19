package task_test

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

func TestTitleFromIssue(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"trim する", "  直す  ", "直す"},
		{"空なら #番号", "", "#12"},
		{"空白だけでも #番号", "  \n ", "#12"},
		{"200 文字ちょうどはそのまま", strings.Repeat("あ", 200), strings.Repeat("あ", 200)},
		{"201 文字は先頭 199 文字 + …", strings.Repeat("あ", 201), strings.Repeat("あ", 199) + "…"},
		{"切った先頭の末尾の空白は除いて … を付ける", strings.Repeat("あ", 197) + "  い" + strings.Repeat("う", 10), strings.Repeat("あ", 197) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := task.TitleFromIssue(tt.raw, 12).String()
			if got != tt.want {
				t.Errorf("TitleFromIssue = %q, want %q", got, tt.want)
			}
			if n := utf8.RuneCountInString(got); n > 200 {
				t.Errorf("length = %d, want <= 200", n)
			}
		})
	}
}

func TestBodyFromIssue(t *testing.T) {
	id := uuid.New()
	b, err := task.BodyFromIssue("見て <@agent:" + id.String() + "> と <@user:" + id.String() + ">")
	if err != nil {
		t.Fatal(err)
	}
	if got := mention.Parse(b.String()); len(got) != 0 {
		t.Errorf("Parse(body) = %v, want 0 件", got)
	}
	if _, err := task.BodyFromIssue(strings.Repeat("a", 100001)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

func TestNewIssueSource(t *testing.T) {
	src, err := task.NewIssueSource(1, "kukv/relaydesk", 7, "https://github.com/kukv/relaydesk/issues/7")
	if err != nil {
		t.Fatal(err)
	}
	if src.RepositoryID() != 1 || src.RepositoryName() != "kukv/relaydesk" || src.Number() != 7 || src.URL() != "https://github.com/kukv/relaydesk/issues/7" {
		t.Errorf("src = %v", src)
	}
	tests := []struct {
		name   string
		repoID int64
		repo   string
		number int
		url    string
	}{
		{"repositoryID 0", 0, "a/b", 1, "https://x"},
		{"number 0", 1, "a/b", 0, "https://x"},
		{"名前が空", 1, "", 1, "https://x"},
		{"URL が空", 1, "a/b", 1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := task.NewIssueSource(tt.repoID, tt.repo, tt.number, tt.url); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("err = %v, want ErrValidation", err)
			}
		})
	}
}

func mustIssueSource(t *testing.T, n int) task.IssueSource {
	t.Helper()
	src, err := task.NewIssueSource(1, "kukv/relaydesk", n, "https://github.com/kukv/relaydesk/issues/7")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestImport(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	src := mustIssueSource(t, 7)

	if _, err := task.Import(f.scope(f.p, access.ProjectRoleViewer), mustNumber(t, 1), mustTitle(t, "取り込み"), task.Body{}, f.backlog(), src); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer err = %v, want ErrForbidden", err)
	}

	got, err := task.Import(f.ps(), mustNumber(t, 1), mustTitle(t, "取り込み"), task.Body{}, f.backlog(), src)
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasIssue || got.Issue.Number() != 7 {
		t.Errorf("issue = %v, %v", got.Issue, got.HasIssue)
	}
	if got.HasParent {
		t.Error("HasParent = true, want false")
	}
	if got.StatusID != f.backlog().ID {
		t.Errorf("StatusID = %v, want backlog", got.StatusID)
	}
}

func TestImport_UnknownStatus(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	other := newFixture(t, project.VisibilityPublic)
	if _, err := task.Import(f.ps(), mustNumber(t, 1), mustTitle(t, "x"), task.Body{}, other.backlog(), mustIssueSource(t, 1)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
}

func TestClone_DoesNotCopyIssue(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x, err := task.Import(f.ps(), mustNumber(t, 1), mustTitle(t, "取り込み"), task.Body{}, f.backlog(), mustIssueSource(t, 7))
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := x.Clone(f.ps(), mustNumber(t, 2), f.backlog())
	if err != nil {
		t.Fatal(err)
	}
	if c.HasIssue || c.Issue != (task.IssueSource{}) {
		t.Errorf("clone issue = %v, %v, want 持たない", c.Issue, c.HasIssue)
	}
}
