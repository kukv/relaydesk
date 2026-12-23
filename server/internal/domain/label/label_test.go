package label_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var wsID = workspace.NewID()

func scopeOf(role access.WorkspaceRole) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(wsID), user.NewID().Principal(), role)
}

func name(t *testing.T, raw string) label.Name {
	t.Helper()
	n, err := label.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func red(t *testing.T) color.Color {
	t.Helper()
	c, err := color.New("#ff0000")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewName(t *testing.T) {
	if n, err := label.NewName("  バグ  "); err != nil || n.String() != "バグ" {
		t.Errorf("trim: got %q, %v", n.String(), err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("あ", 51)} {
		if _, err := label.NewName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%q): got %v, want ErrValidation", raw, err)
		}
	}
	if _, err := label.NewName(strings.Repeat("あ", 50)); err != nil {
		t.Errorf("50 chars: %v", err)
	}
}

// ラベルの管理(作成・変更・削除)はワークスペースの管理者だけ。
func TestLabel_RequiresConfigure(t *testing.T) {
	member, admin := scopeOf(access.RoleMember), scopeOf(access.RoleAdmin)
	if _, err := label.Create(member, name(t, "バグ"), red(t)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Create by member: got %v, want ErrForbidden", err)
	}
	l, err := label.Create(admin, name(t, "バグ"), red(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Update(member, name(t, "不具合"), red(t)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Update by member: got %v, want ErrForbidden", err)
	}
	if err := l.CanDelete(member); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("CanDelete by member: got %v, want ErrForbidden", err)
	}
	if err := l.CanDelete(admin); err != nil {
		t.Errorf("CanDelete by admin: %v", err)
	}
	u, err := l.Update(admin, name(t, "不具合"), red(t))
	if err != nil || u.Name.String() != "不具合" || u.ID != l.ID || u.WorkspaceID != wsID {
		t.Errorf("Update by admin: %+v, %v", u, err)
	}
}

// 別のワークスペースのラベルは、権限があっても存在を漏らさず ErrNotFound。
func TestLabel_OtherWorkspace(t *testing.T) {
	l, err := label.Create(scopeOf(access.RoleAdmin), name(t, "バグ"), red(t))
	if err != nil {
		t.Fatal(err)
	}
	other := access.GrantWorkspace(uuid.UUID(workspace.NewID()), user.NewID().Principal(), access.RoleAdmin)
	if _, err := l.Update(other, name(t, "x"), red(t)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Update: got %v, want ErrNotFound", err)
	}
	if err := l.CanDelete(other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("CanDelete: got %v, want ErrNotFound", err)
	}
}

func TestCheckCount(t *testing.T) {
	if err := label.CheckCount(label.MaxPerWorkspace - 1); err != nil {
		t.Errorf("上限ちょうどになる作成: %v", err)
	}
	for _, n := range []int{label.MaxPerWorkspace, label.MaxPerWorkspace + 1} {
		if err := label.CheckCount(n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("CheckCount(%d): got %v, want ErrValidation", n, err)
		}
	}
	// web の limitMessage.ts がこの文言を見ている。
	if err := label.CheckCount(label.MaxPerWorkspace); err == nil || !strings.Contains(err.Error(), "at most 500 labels") {
		t.Errorf("文言: %v", err)
	}
}
