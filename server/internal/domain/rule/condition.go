package rule

import (
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
)

// ConditionKind は条件の種類。
type ConditionKind string

const (
	ConditionStatus    ConditionKind = "status"
	ConditionLabel     ConditionKind = "label"
	ConditionProperty  ConditionKind = "property"
	ConditionIsSubtask ConditionKind = "is_subtask"
	// ConditionAllPullRequestsMerged は紐づいたプルリクエストが 1 件以上あり、すべてマージ済みのとき。
	ConditionAllPullRequestsMerged ConditionKind = "all_pull_requests_merged"
)

func ParseConditionKind(raw string) (ConditionKind, error) {
	switch k := ConditionKind(raw); k {
	case ConditionStatus, ConditionLabel, ConditionProperty, ConditionIsSubtask, ConditionAllPullRequestsMerged:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid condition kind %q", domain.ErrValidation, raw)
}

func (k ConditionKind) IsStatus() bool                { return k == ConditionStatus }
func (k ConditionKind) IsLabel() bool                 { return k == ConditionLabel }
func (k ConditionKind) IsProperty() bool              { return k == ConditionProperty }
func (k ConditionKind) IsSubtask() bool               { return k == ConditionIsSubtask }
func (k ConditionKind) IsAllPullRequestsMerged() bool { return k == ConditionAllPullRequestsMerged }

// UsesOperator は比較(Op)を使う種類かを返す。is_subtask と all_pull_requests_merged は使わない。
func (k ConditionKind) UsesOperator() bool { return !k.IsSubtask() && !k.IsAllPullRequestsMerged() }

// Operator は条件の比較。
type Operator string

const (
	OpEq          Operator = "eq"
	OpNeq         Operator = "neq"
	OpEmpty       Operator = "empty"
	OpNotEmpty    Operator = "not_empty"
	OpContains    Operator = "contains"
	OpNotContains Operator = "not_contains"
	OpGt          Operator = "gt"
	OpLt          Operator = "lt"
)

func ParseOperator(raw string) (Operator, error) {
	switch o := Operator(raw); o {
	case OpEq, OpNeq, OpEmpty, OpNotEmpty, OpContains, OpNotContains, OpGt, OpLt:
		return o, nil
	}
	return "", fmt.Errorf("%w: invalid operator %q", domain.ErrValidation, raw)
}

func (o Operator) IsEq() bool          { return o == OpEq }
func (o Operator) IsNeq() bool         { return o == OpNeq }
func (o Operator) IsEmpty() bool       { return o == OpEmpty }
func (o Operator) IsNotEmpty() bool    { return o == OpNotEmpty }
func (o Operator) IsContains() bool    { return o == OpContains }
func (o Operator) IsNotContains() bool { return o == OpNotContains }
func (o Operator) IsGt() bool          { return o == OpGt }
func (o Operator) IsLt() bool          { return o == OpLt }

// takesValue は比較に値を使う演算子かを返す(empty・not_empty は使わない)。
func (o Operator) takesValue() bool { return !o.IsEmpty() && !o.IsNotEmpty() }

// usableFor は型 t のプロパティにこの演算子を使えるかを返す。どの型も eq・neq・empty・not_empty、選択肢と人は
// contains・not_contains も、数値と日付は gt・lt も使える。
func (o Operator) usableFor(t property.Type) bool {
	switch {
	case o.IsEq(), o.IsNeq(), o.IsEmpty(), o.IsNotEmpty():
		return true
	case o.IsContains(), o.IsNotContains():
		return t.IsSelect() || t.IsPerson()
	case o.IsGt(), o.IsLt():
		return t.IsNumber() || t.IsDate()
	}
	return false
}

// Condition はルールの条件。Kind に応じて次を使う。
//
//   - status: Op(eq・neq)と Status
//   - label: Op(contains・not_contains)と Label
//   - property: Op と Property と Value。Value は eq・neq・gt・lt なら定義の型の値の JSON、contains・not_contains
//     なら選択肢 ID か利用者 ID の JSON 文字列 1 つ、empty・not_empty なら使わない
//   - is_subtask: Subtask(true なら子タスクのとき、false なら子タスクでないときに当たる)。Op は使わない
//   - all_pull_requests_merged: 何も使わない(紐づいたプルリクエストが 1 件以上あり、すべてマージ済みのとき当たる)
type Condition struct {
	Kind     ConditionKind
	Op       Operator
	Status   StatusRef
	Label    label.ID
	Property property.ID
	Value    json.RawMessage
	Subtask  bool
}

// Holds は出来事の時点の写し s がこの条件を満たすかを返す。statuses と defs に無い(消えた)ステータス・
// プロパティを使う条件は、どの演算子でも満たさない。
func (c Condition) Holds(s occurrence.Snapshot, statuses map[status.ID]status.Status, defs map[property.ID]property.Definition) bool {
	switch {
	case c.Kind.IsStatus():
		st, ok := statuses[s.Status]
		if !ok {
			return false
		}
		return c.Status.Matches(st) == c.Op.IsEq()
	case c.Kind.IsLabel():
		return slices.Contains(s.Labels, c.Label) == c.Op.IsContains()
	case c.Kind.IsProperty():
		def, ok := defs[c.Property]
		if !ok {
			return false
		}
		v, has := s.Properties[c.Property]
		return c.holdsProperty(def, v, has)
	case c.Kind.IsSubtask():
		return s.HasParent == c.Subtask
	case c.Kind.IsAllPullRequestsMerged():
		return s.PullRequests.AllMerged()
	}
	return false
}

// holdsProperty はプロパティ def の値 v(has が false なら値なし)が条件を満たすかを返す。neq・not_empty・
// not_contains は、それぞれ eq・empty・contains のちょうど否定。text・url は、写しの値も条件の値もハッシュに置き換えて
// から比べる(写しはハッシュの値を持ち、置き換える前に書いた出来事の写しは生の値を持つ。Hashed は置き換え済みの値を
// 変えないので、どちらでも同じ結果になる)。空の値は空のままなので、empty・not_empty も変わらない。
func (c Condition) holdsProperty(def property.Definition, v property.Value, has bool) bool {
	var cur json.RawMessage
	if has {
		cur = v.Hashed().JSON()
	}
	present := has && !blank(cur)
	switch {
	case c.Op.IsEmpty(), c.Op.IsNotEmpty():
		return present == c.Op.IsNotEmpty()
	case c.Op.IsEq(), c.Op.IsNeq():
		eq := false
		if want, err := def.DecodeStored(c.Value); present && err == nil {
			eq = sameValue(cur, want.Hashed().JSON())
		}
		return eq == c.Op.IsEq()
	case c.Op.IsContains(), c.Op.IsNotContains():
		in := false
		if id, ok := idIn(c.Value); present && ok {
			in = slices.Contains(ids(cur), id)
		}
		return in == c.Op.IsContains()
	case c.Op.IsGt(), c.Op.IsLt():
		want, err := def.DecodeStored(c.Value)
		if !present || err != nil {
			return false
		}
		d, ok := compare(cur, want.JSON())
		return ok && ((c.Op.IsGt() && d > 0) || (c.Op.IsLt() && d < 0))
	}
	return false
}

// Validate は条件の形を確かめる。種類ごとに使える演算子と、プロパティの型ごとに使える演算子(Operator の
// usableFor)・値の形に合わなければ ErrValidation。defs に無いプロパティは unknown property。
func (c Condition) Validate(defs map[property.ID]property.Definition) error {
	_, err := c.normalize(defs)
	return err
}

// normalize は Validate と同じ検証をし、プロパティの値を定義の型の正規の JSON にした条件を返す。
func (c Condition) normalize(defs map[property.ID]property.Definition) (Condition, error) {
	if _, err := ParseConditionKind(string(c.Kind)); err != nil {
		return Condition{}, err
	}
	switch {
	case c.Kind.IsStatus():
		if !c.Op.IsEq() && !c.Op.IsNeq() {
			return Condition{}, invalidOp(c)
		}
		if err := c.Status.validate(); err != nil {
			return Condition{}, err
		}
	case c.Kind.IsLabel():
		if !c.Op.IsContains() && !c.Op.IsNotContains() {
			return Condition{}, invalidOp(c)
		}
	case c.Kind.IsProperty():
		return c.normalizeProperty(defs)
	}
	return c, nil
}

func (c Condition) normalizeProperty(defs map[property.ID]property.Definition) (Condition, error) {
	def, ok := defs[c.Property]
	if !ok {
		return Condition{}, fmt.Errorf("%w: unknown property", domain.ErrValidation)
	}
	if _, err := ParseOperator(string(c.Op)); err != nil {
		return Condition{}, err
	}
	if !c.Op.usableFor(def.Type) {
		return Condition{}, invalidOp(c)
	}
	switch {
	case !c.Op.takesValue():
		c.Value = nil
	case c.Op.IsContains(), c.Op.IsNotContains():
		id, ok := idIn(c.Value)
		if !ok {
			return Condition{}, fmt.Errorf("%w: contains needs an id", domain.ErrValidation)
		}
		if def.Type.IsSelect() && !hasOption(def, property.OptionID(id)) {
			return Condition{}, fmt.Errorf("%w: unknown option", domain.ErrValidation)
		}
		c.Value, _ = json.Marshal(id.String())
	default:
		v, err := def.DecodeStored(c.Value)
		if err != nil {
			return Condition{}, err
		}
		for _, id := range ids(v.JSON()) {
			if def.Type.IsSelect() && !hasOption(def, property.OptionID(id)) {
				return Condition{}, fmt.Errorf("%w: unknown option", domain.ErrValidation)
			}
		}
		c.Value = v.JSON()
	}
	return c, nil
}

func invalidOp(c Condition) error {
	return fmt.Errorf("%w: operator %q cannot be used for this %s condition", domain.ErrValidation, c.Op, c.Kind)
}

func hasOption(def property.Definition, id property.OptionID) bool {
	return slices.ContainsFunc(def.Options, func(o property.Option) bool { return o.ID == id })
}

// blank は値の JSON が空の文字列・空の配列かを返す。
func blank(raw json.RawMessage) bool {
	var x any
	if err := json.Unmarshal(raw, &x); err != nil {
		return true
	}
	switch v := x.(type) {
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case nil:
		return true
	}
	return false
}

// idIn は JSON 文字列 1 つの ID を読む。
func idIn(raw json.RawMessage) (uuid.UUID, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return uuid.UUID{}, false
	}
	id, err := uuid.Parse(s)
	return id, err == nil
}

// ids は値の JSON(ID の文字列 1 つか、その配列)に含まれる ID を返す。ID として読めないものは飛ばす。
func ids(raw json.RawMessage) []uuid.UUID {
	var ss []string
	if err := json.Unmarshal(raw, &ss); err != nil {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil
		}
		ss = []string{s}
	}
	out := make([]uuid.UUID, 0, len(ss))
	for _, s := range ss {
		if id, err := uuid.Parse(s); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// sameValue は 2 つの値の JSON が同じ値かを返す。配列(複数選択・人)は順序を問わない集合として比べる。
func sameValue(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xs, xok := x.([]any)
	ys, yok := y.([]any)
	if xok && yok {
		return reflect.DeepEqual(sortedStrings(xs), sortedStrings(ys))
	}
	return reflect.DeepEqual(x, y)
}

func sortedStrings(xs []any) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		out = append(out, fmt.Sprint(x))
	}
	slices.Sort(out)
	return out
}

// compare は数値どうし、または日付(YYYY-MM-DD の文字列)どうしを比べる。比べられなければ false。
func compare(a, b json.RawMessage) (int, bool) {
	var x, y float64
	if json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil {
		return cmp.Compare(x, y), true
	}
	var s, t string
	if json.Unmarshal(a, &s) == nil && json.Unmarshal(b, &t) == nil {
		return cmp.Compare(s, t), true
	}
	return 0, false
}
