package rule_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

func TestNewName(t *testing.T) {
	if n, err := rule.NewName("  親をキャンセル  "); err != nil || n.String() != "親をキャンセル" {
		t.Errorf("NewName = %q, %v", n, err)
	}
	for _, s := range []string{"", "   ", strings.Repeat("あ", 101)} {
		if _, err := rule.NewName(s); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%d runes) = %v, want ErrValidation", len([]rune(s)), err)
		}
	}
	if _, err := rule.NewName(strings.Repeat("あ", 100)); err != nil {
		t.Errorf("NewName(100 runes) = %v", err)
	}
}

func TestRule_Create_Permissions(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name       string
		ws         access.WorkspaceScope
		ps         access.ProjectScope
		hasProject bool
		wantErr    error
	}{
		{"ワークスペースの層: 管理者", wsScope(access.RoleAdmin), access.ProjectScope{}, false, nil},
		{"ワークスペースの層: メンバー", wsScope(access.RoleMember), access.ProjectScope{}, false, domain.ErrForbidden},
		{"プロジェクトの層: participant", wsScope(access.RoleMember), pjScope(access.RoleMember, access.ProjectRoleParticipant), true, domain.ErrForbidden},
		{"プロジェクトの層: owner", wsScope(access.RoleMember), pjScope(access.RoleMember, access.ProjectRoleOwner), true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := rule.Create(tt.ws, tt.ps, tt.hasProject, input(t), f.catalog())
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.WorkspaceID != wsID || r.Scope.IsProject() != tt.hasProject {
				t.Errorf("rule = %+v", r)
			}
			if pid, ok := r.Scope.Project(); tt.hasProject && (!ok || pid != pjID) {
				t.Errorf("Scope.Project = %v, %v", pid, ok)
			}
		})
	}
}

func TestRule_Create_Limits(t *testing.T) {
	f := newFixture(t)
	cond := rule.Condition{Kind: rule.ConditionIsSubtask, Subtask: true}
	act := rule.Action{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: f.label.ID}
	repeat := func(n int) ([]rule.Condition, []rule.Action) {
		cs, as := make([]rule.Condition, n), make([]rule.Action, n)
		for i := range n {
			cs[i], as[i] = cond, act
		}
		return cs, as
	}
	ten, tenActs := repeat(10)
	eleven, elevenActs := repeat(11)

	tests := []struct {
		name string
		edit func(*rule.Input)
		ok   bool
	}{
		{"条件 10・アクション 10", func(in *rule.Input) { in.Conditions, in.Actions = ten, tenActs }, true},
		{"条件 11", func(in *rule.Input) { in.Conditions = eleven }, false},
		{"アクション 0", func(in *rule.Input) { in.Actions = nil }, false},
		{"アクション 11", func(in *rule.Input) { in.Actions = elevenActs }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := input(t)
			tt.edit(&in)
			_, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, in, f.catalog())
			if tt.ok && err != nil {
				t.Errorf("err = %v, want nil", err)
			}
			if !tt.ok && !errors.Is(err, domain.ErrValidation) {
				t.Errorf("err = %v, want ErrValidation", err)
			}
		})
	}
}

func TestRule_Create_Validation(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name string
		edit func(*rule.Input)
	}{
		{"重複扱いのステータスへの set_status", func(in *rule.Input) {
			in.Actions = []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByStatus(st("Duplicate").ID)}}
		}},
		{"知らないステータスへの set_status", func(in *rule.Input) {
			in.Actions = []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByStatus(status.NewID())}}
		}},
		{"知らないラベル", func(in *rule.Input) {
			in.Actions = []rule.Action{{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: label.NewID()}}
		}},
		{"メンバーでない担当者", func(in *rule.Input) {
			in.Actions = []rule.Action{{Kind: rule.ActionAddAssignee, Target: rule.TargetSelf, Assignee: task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(user.NewID())}}}
		}},
		{"set_property の値が型に合わない", func(in *rule.Input) {
			in.Actions = []rule.Action{{Kind: rule.ActionSetProperty, Target: rule.TargetSelf, Property: f.number.ID, Value: raw(t, "x")}}
		}},
		{"本文の無いコメント", func(in *rule.Input) {
			in.Actions = []rule.Action{{Kind: rule.ActionPostComment, Target: rule.TargetSelf}}
		}},
		{"対象の無いアクション", func(in *rule.Input) {
			in.Actions = []rule.Action{{Kind: rule.ActionAddLabel, Label: f.label.ID}}
		}},
		{"知らないトリガー", func(in *rule.Input) { in.Trigger = rule.Trigger{Kind: "pr_merged"} }},
		{"ステータスの変更以外に変更後の指定", func(in *rule.Input) {
			in.Trigger = rule.Trigger{Kind: rule.TriggerTaskCreated, To: rule.ByCategory(status.CategoryDone), HasTo: true}
		}},
		{"変更後の指定が空", func(in *rule.Input) { in.Trigger = rule.Trigger{Kind: rule.TriggerStatusChanged, HasTo: true} }},
		{"更新以外に項目の指定", func(in *rule.Input) {
			in.Trigger = rule.Trigger{Kind: rule.TriggerCommentAdded, Fields: []activity.Field{activity.FieldLabels}}
		}},
		{"テキストに gt の条件", func(in *rule.Input) {
			in.Conditions = []rule.Condition{{Kind: rule.ConditionProperty, Op: rule.OpGt, Property: f.text.ID, Value: raw(t, "a")}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := input(t)
			tt.edit(&in)
			if _, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, in, f.catalog()); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("err = %v, want ErrValidation", err)
			}
		})
	}
}

func TestRule_Create_RejectsDuplicateStatusAction(t *testing.T) {
	f := newFixture(t)
	in := input(t)
	in.Actions = []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByStatus(st("Duplicate").ID)}}
	if _, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, in, f.catalog()); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
	in.Actions[0].Status = rule.ByStatus(st("Cancel").ID)
	if _, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, in, f.catalog()); err != nil {
		t.Errorf("Cancel: err = %v", err)
	}
}

// 作った後の入力の書き換えが、ルールに漏れない。
func TestRule_Create_ClonesInput(t *testing.T) {
	f := newFixture(t)
	in := input(t)
	in.Conditions = []rule.Condition{{Kind: rule.ConditionIsSubtask, Subtask: true}}
	r, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, in, f.catalog())
	if err != nil {
		t.Fatal(err)
	}
	in.Conditions[0].Subtask = false
	in.Actions[0].Target = rule.TargetSelf
	if !r.Conditions[0].Subtask || !r.Actions[0].Target.IsChildren() {
		t.Error("rule shares slices with the input")
	}
}

func TestRule_Update_SetEnabled_Delete_CanEdit(t *testing.T) {
	f := newFixture(t)
	wsRule, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, input(t), f.catalog())
	if err != nil {
		t.Fatal(err)
	}
	pjRule, err := rule.Create(wsScope(access.RoleMember), pjScope(access.RoleMember, access.ProjectRoleOwner), true, input(t), f.catalog())
	if err != nil {
		t.Fatal(err)
	}
	other := access.GrantProject(wsScope(access.RoleAdmin), uuid.UUID(project.NewID()), access.ProjectRoleOwner)
	otherWS := access.GrantWorkspace(uuid.New(), alice.Principal(), access.RoleAdmin)

	tests := []struct {
		name       string
		r          rule.Rule
		ws         access.WorkspaceScope
		ps         access.ProjectScope
		hasProject bool
		wantErr    error
	}{
		{"ワークスペースの層: 管理者", wsRule, wsScope(access.RoleAdmin), access.ProjectScope{}, false, nil},
		{"ワークスペースの層: メンバー", wsRule, wsScope(access.RoleMember), access.ProjectScope{}, false, domain.ErrForbidden},
		{"ワークスペースの層: 別のワークスペース", wsRule, otherWS, access.ProjectScope{}, false, domain.ErrNotFound},
		{"プロジェクトの層: owner", pjRule, wsScope(access.RoleMember), pjScope(access.RoleMember, access.ProjectRoleOwner), true, nil},
		{"プロジェクトの層: participant", pjRule, wsScope(access.RoleMember), pjScope(access.RoleMember, access.ProjectRoleParticipant), true, domain.ErrForbidden},
		{"プロジェクトの層: 別のプロジェクト", pjRule, wsScope(access.RoleAdmin), other, true, domain.ErrNotFound},
		{"プロジェクトの層: プロジェクトのスコープなし", pjRule, wsScope(access.RoleAdmin), access.ProjectScope{}, false, domain.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := input(t)
			in.Name = ruleName(t, "改名")
			in.Enabled = false
			got, err := tt.r.Update(tt.ws, tt.ps, tt.hasProject, in, f.catalog())
			if !errors.Is(err, tt.wantErr) && (tt.wantErr != nil || err != nil) {
				t.Errorf("Update err = %v, want %v", err, tt.wantErr)
			}
			if err == nil && (got.Name.String() != "改名" || got.Enabled || got.ID != tt.r.ID || got.Scope != tt.r.Scope) {
				t.Errorf("Update = %+v", got)
			}
			en, err := tt.r.SetEnabled(tt.ws, tt.ps, tt.hasProject, false)
			if !errors.Is(err, tt.wantErr) && (tt.wantErr != nil || err != nil) {
				t.Errorf("SetEnabled err = %v, want %v", err, tt.wantErr)
			}
			if err == nil && en.Enabled {
				t.Error("SetEnabled(false) left the rule enabled")
			}
			if err := tt.r.Delete(tt.ws, tt.ps, tt.hasProject); !errors.Is(err, tt.wantErr) && (tt.wantErr != nil || err != nil) {
				t.Errorf("Delete err = %v, want %v", err, tt.wantErr)
			}
			if got := tt.r.CanEdit(tt.ws, tt.ps, tt.hasProject); got != (tt.wantErr == nil) {
				t.Errorf("CanEdit = %v, want %v", got, tt.wantErr == nil)
			}
		})
	}
}

func TestReorder(t *testing.T) {
	f := newFixture(t)
	var rs []rule.Rule
	for range 3 {
		r, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, input(t), f.catalog())
		if err != nil {
			t.Fatal(err)
		}
		rs = append(rs, r)
	}
	got, err := rule.Reorder(wsScope(access.RoleAdmin), access.ProjectScope{}, false, rs, []rule.ID{rs[2].ID, rs[0].ID, rs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ID != rs[2].ID || got[0].Position != 0 || got[2].ID != rs[1].ID || got[2].Position != 2 {
		t.Errorf("Reorder = %+v", got)
	}
	if _, err := rule.Reorder(wsScope(access.RoleAdmin), access.ProjectScope{}, false, rs, []rule.ID{rs[0].ID, rs[0].ID, rs[1].ID}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("duplicate ids: err = %v, want ErrValidation", err)
	}
	if _, err := rule.Reorder(wsScope(access.RoleMember), access.ProjectScope{}, false, rs, []rule.ID{rs[2].ID, rs[0].ID, rs[1].ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, err := rule.Reorder(wsScope(access.RoleMember), access.ProjectScope{}, false, nil, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member, empty layer: err = %v, want ErrForbidden", err)
	}
	if _, err := rule.Reorder(wsScope(access.RoleMember), pjScope(access.RoleMember, access.ProjectRoleParticipant), true, nil, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant, empty layer: err = %v, want ErrForbidden", err)
	}
}
