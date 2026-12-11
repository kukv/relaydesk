package property

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"unicode/utf8"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

const maxTextLength = 2000

// Value はタスクに付けるプロパティの値。型ごとに検証済みの値を持ち、ParseValue だけが作る。
type Value struct {
	typ     Type
	text    string // text と url
	number  float64
	date    calendar.Date
	options []OptionID // single_select(1 つ)と multi_select
	people  []user.ID
	checked bool
}

// ParseValue は raw をこの定義の型の値として検証する。isMember は人の値に渡された人がワークスペースのメンバーかを返す。
// current はタスクの今の値(hasCurrent が false なら無い)で、アーカイブ済みの選択肢も今の値に含まれていれば保てる。
//
//   - text: 0〜2000 文字の文字列
//   - number: 有限の数
//   - date: YYYY-MM-DD
//   - single_select: 選択肢の ID。アーカイブ済みは今の値と同じときだけ
//   - multi_select: 重複の無い選択肢の ID の配列。新しく足すものはアーカイブされていないこと
//   - person: 重複の無い、ワークスペースのメンバーの利用者 ID の配列
//   - url: http / https の絶対 URL
//   - checkbox: 真偽値
//
// null や型の違う JSON を含め、不正な値はすべて ErrValidation。
func (d Definition) ParseValue(raw json.RawMessage, isMember func(user.ID) bool, current Value, hasCurrent bool) (Value, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return Value{}, fmt.Errorf("%w: property value must not be null", domain.ErrValidation)
	}
	var keep []OptionID
	if hasCurrent && current.typ == d.Type {
		keep = current.options
	}
	v := Value{typ: d.Type}
	switch {
	case d.Type.IsText():
		if err := decode(raw, &v.text); err != nil {
			return Value{}, err
		}
		if utf8.RuneCountInString(v.text) > maxTextLength {
			return Value{}, fmt.Errorf("%w: text must be at most %d characters", domain.ErrValidation, maxTextLength)
		}
	case d.Type.IsNumber():
		if err := decode(raw, &v.number); err != nil {
			return Value{}, err
		}
		if math.IsInf(v.number, 0) || math.IsNaN(v.number) {
			return Value{}, fmt.Errorf("%w: number must be finite", domain.ErrValidation)
		}
	case d.Type.IsDate():
		var s string
		if err := decode(raw, &s); err != nil {
			return Value{}, err
		}
		date, err := calendar.ParseDate(s)
		if err != nil {
			return Value{}, err
		}
		v.date = date
	case d.Type.IsSingleSelect():
		var s string
		if err := decode(raw, &s); err != nil {
			return Value{}, err
		}
		opts, err := d.parseOptions([]string{s}, keep)
		if err != nil {
			return Value{}, err
		}
		v.options = opts
	case d.Type.IsMultiSelect():
		var ss []string
		if err := decode(raw, &ss); err != nil {
			return Value{}, err
		}
		opts, err := d.parseOptions(ss, keep)
		if err != nil {
			return Value{}, err
		}
		v.options = opts
	case d.Type.IsPerson():
		people, err := parsePeople(raw, isMember)
		if err != nil {
			return Value{}, err
		}
		v.people = people
	case d.Type.IsURL():
		if err := decode(raw, &v.text); err != nil {
			return Value{}, err
		}
		u, err := url.Parse(v.text)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Value{}, fmt.Errorf("%w: url must be an absolute http or https url", domain.ErrValidation)
		}
	case d.Type.IsCheckbox():
		if err := decode(raw, &v.checked); err != nil {
			return Value{}, err
		}
	default:
		return Value{}, fmt.Errorf("unknown property type %q", d.Type)
	}
	return v, nil
}

// parseOptions は選択肢の ID を検証して返す。重複・この定義に無い ID は ErrValidation。アーカイブ済みの選択肢は
// keep(今の値)に含まれるときだけ通す。
func (d Definition) parseOptions(raw []string, keep []OptionID) ([]OptionID, error) {
	out := make([]OptionID, 0, len(raw))
	for _, s := range raw {
		id, err := ParseOptionID(s)
		if err != nil {
			return nil, err
		}
		if slices.Contains(out, id) {
			return nil, fmt.Errorf("%w: duplicate option", domain.ErrValidation)
		}
		i := slices.IndexFunc(d.Options, func(o Option) bool { return o.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("%w: unknown option", domain.ErrValidation)
		}
		if d.Options[i].Archived && !slices.Contains(keep, id) {
			return nil, fmt.Errorf("%w: option is archived", domain.ErrValidation)
		}
		out = append(out, id)
	}
	return out, nil
}

// parsePeople は利用者 ID の配列を検証して返す。重複・メンバーでない人は ErrValidation。
func parsePeople(raw json.RawMessage, isMember func(user.ID) bool) ([]user.ID, error) {
	var ss []string
	if err := decode(raw, &ss); err != nil {
		return nil, err
	}
	out := make([]user.ID, 0, len(ss))
	for _, s := range ss {
		id, err := user.ParseID(s)
		if err != nil {
			return nil, fmt.Errorf("%w: unknown user", domain.ErrValidation)
		}
		if slices.Contains(out, id) {
			return nil, fmt.Errorf("%w: duplicate user", domain.ErrValidation)
		}
		if !isMember(id) {
			return nil, fmt.Errorf("%w: unknown user", domain.ErrValidation)
		}
		out = append(out, id)
	}
	return out, nil
}

func decode(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: invalid property value", domain.ErrValidation)
	}
	return nil
}

// JSON は値を型に応じた JSON で返す(選択肢と人は ID の文字列、date は YYYY-MM-DD)。ゼロ値は null。
func (v Value) JSON() json.RawMessage {
	var x any
	switch {
	case v.typ.IsText(), v.typ.IsURL():
		x = v.text
	case v.typ.IsNumber():
		x = v.number
	case v.typ.IsDate():
		x = v.date.String()
	case v.typ.IsSingleSelect():
		x = v.options[0].String()
	case v.typ.IsMultiSelect():
		ids := make([]string, 0, len(v.options))
		for _, id := range v.options {
			ids = append(ids, id.String())
		}
		x = ids
	case v.typ.IsPerson():
		ids := make([]string, 0, len(v.people))
		for _, id := range v.people {
			ids = append(ids, id.String())
		}
		x = ids
	case v.typ.IsCheckbox():
		x = v.checked
	}
	// 検証済みの文字列・有限の数・真偽値だけを持つので失敗しない。
	b, _ := json.Marshal(x)
	return b
}
