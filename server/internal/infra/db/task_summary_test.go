package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// 一覧の読み取りは本文の列を SELECT しない。DB には繋がず(DryRun)、組み立てた SQL を確かめる。
func TestTaskRepository_ListsDoNotSelectBody(t *testing.T) {
	gdb, err := gorm.Open(postgres.Open("host=unused"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	var sqls []string
	if err := gdb.Callback().Query().After("gorm:query").Register("test:sql", func(tx *gorm.DB) {
		sqls = append(sqls, tx.Statement.SQL.String())
	}); err != nil {
		t.Fatal(err)
	}
	repo := db.NewTaskRepository(gdb)
	ws := access.GrantWorkspace(uuid.New(), principal.Principal{Kind: principal.KindUser, ID: uuid.New()}, access.RoleMember)
	ps := access.GrantProject(ws, uuid.New(), access.ProjectRoleOwner)

	ctx := context.Background()
	for name, list := range map[string]func() error{
		"ListByProject": func() error { _, _, err := repo.ListByProject(ctx, ps, task.Cursor{}, task.PageSize{}); return err },
		"ListAssignedTo": func() error {
			_, _, err := repo.ListAssignedTo(ctx, ws, ws.Principal(), nil, task.Cursor{}, task.PageSize{})
			return err
		},
		"ListVisible": func() error { _, _, err := repo.ListVisible(ctx, ws, task.Cursor{}, task.PageSize{}); return err },
	} {
		sqls = nil
		if err := list(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(sqls) == 0 {
			t.Fatalf("%s: no query", name)
		}
		got := sqls[len(sqls)-1]
		if !strings.Contains(got, `"tasks"."title"`) || strings.Contains(got, "body") || strings.Contains(got, "*") || !strings.Contains(got, "LIMIT") {
			t.Errorf("%s: %s", name, got)
		}
	}
}
