package rule_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var (
	wsID  = workspace.NewID()
	pjID  = project.NewID()
	alice = user.NewID()
)

// set は status.Defaults の並び(Backlog・ToDo・In Progress・On Hold・In Review・Done・Cancel・Duplicate)のステータス。
var set = status.Defaults(wsID)

func st(name string) status.Status {
	for _, s := range set.Statuses {
		if s.Name.String() == name {
			return s
		}
	}
	panic("no status " + name)
}

func statusMap(s status.Set) map[status.ID]status.Status {
	m := make(map[status.ID]status.Status, len(s.Statuses))
	for _, x := range s.Statuses {
		m[x.ID] = x
	}
	return m
}

func wsScope(role access.WorkspaceRole) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(wsID), alice.Principal(), role)
}

func pjScope(wsRole access.WorkspaceRole, role access.ProjectRole) access.ProjectScope {
	return access.GrantProject(wsScope(wsRole), uuid.UUID(pjID), role)
}

func ruleName(t *testing.T, raw string) rule.Name {
	t.Helper()
	n, err := rule.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func propName(t *testing.T, raw string) property.Name {
	t.Helper()
	n, err := property.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func gray(t *testing.T) color.Color {
	t.Helper()
	c, err := color.New("#999999")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fixture はテストで使うカタログ一式。
type fixture struct {
	label  label.Label
	text   property.Definition
	number property.Definition
	date   property.Definition
	single property.Definition
	multi  property.Definition
	person property.Definition
	check  property.Definition
	teamID team.ID
	agent  principal.Principal
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	def := func(name string, typ property.Type, opts ...string) property.Definition {
		in := make([]property.OptionInput, 0, len(opts))
		for _, o := range opts {
			in = append(in, property.OptionInput{Name: propName(t, o), Color: gray(t)})
		}
		d, err := property.CreateShared(wsScope(access.RoleAdmin), propName(t, name), typ, in)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	ln, err := label.NewName("bug")
	if err != nil {
		t.Fatal(err)
	}
	return fixture{
		label:  label.Label{ID: label.NewID(), WorkspaceID: wsID, Name: ln, Color: gray(t)},
		text:   def("メモ", property.TypeText),
		number: def("見積", property.TypeNumber),
		date:   def("締切", property.TypeDate),
		single: def("優先度", property.TypeSingleSelect, "高", "低"),
		multi:  def("領域", property.TypeMultiSelect, "web", "server"),
		person: def("レビュアー", property.TypePerson),
		check:  def("確認済み", property.TypeCheckbox),
		teamID: team.NewID(),
		agent:  principal.Principal{Kind: principal.KindAgent, ID: uuid.New()},
	}
}

func (f fixture) catalog() rule.Catalog {
	props := map[property.ID]property.Definition{}
	for _, d := range []property.Definition{f.text, f.number, f.date, f.single, f.multi, f.person, f.check} {
		props[d.ID] = d
	}
	return rule.Catalog{
		Statuses:   statusMap(set),
		Labels:     map[label.ID]label.Label{f.label.ID: f.label},
		Properties: props,
		Members:    map[principal.Principal]bool{alice.Principal(): true, f.agent: true},
		Teams:      map[team.ID]bool{f.teamID: true},
	}
}

func (f fixture) defs() map[property.ID]property.Definition {
	return f.catalog().Properties
}

// value は定義 d の保存済みの値 v を作る。
func value(t *testing.T, d property.Definition, v any) property.Value {
	t.Helper()
	pv, err := d.DecodeStored(raw(t, v))
	if err != nil {
		t.Fatal(err)
	}
	return pv
}

func optionID(d property.Definition, i int) string {
	return d.Options[i].ID.String()
}

// input は最小の正しいルールの入力(ステータスの変更で、子を Cancel の分類にする)。
func input(t *testing.T) rule.Input {
	t.Helper()
	return rule.Input{
		Name:    ruleName(t, "子もキャンセル"),
		Enabled: true,
		Trigger: rule.Trigger{Kind: rule.TriggerStatusChanged, To: rule.ByCategory(status.CategoryCanceled), HasTo: true},
		Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetChildren, Status: rule.ByCategory(status.CategoryCanceled)}},
	}
}
