package property

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

// Value はタスクに付けるプロパティの値。型ごとの値を持ち、ParseValue(新しく受け取る値)と DecodeStored(保存済みの値)
// だけが作る。Hashed と DecodeHashed は、出来事の写しに載せる、text・url の値をハッシュに置き換えた値を作る。
type Value struct {
	typ     Type
	text    string // text と url。hashed なら値の SHA-256 の 16 進(空の値は空)
	hashed  bool
	number  float64
	date    calendar.Date
	options []OptionID // single_select(1 つ)と multi_select
	people  []user.ID
	checked bool
}

// ParseValue は raw をこの定義の型の値として検証する。isMember は人の値に渡された人がワークスペースのメンバーかを返す。
// current はタスクの今の値(hasCurrent が false なら無い)で、アーカイブ済みの選択肢・ワークスペースから外れた人も
// 今の値に含まれていれば保てる。
//
//   - text: 0〜2000 文字の文字列
//   - number: 有限の数
//   - date: YYYY-MM-DD
//   - single_select: 選択肢の ID。アーカイブ済みは今の値と同じときだけ
//   - multi_select: 重複の無い選択肢の ID の配列。新しく足すものはアーカイブされていないこと
//   - person: 重複の無い利用者 ID の配列。新しく足す人はワークスペースのメンバーであること(今の値の人は外れていても保てる)
//   - url: 2000 文字までの http / https の絶対 URL
//   - checkbox: 真偽値
//
// null や型の違う JSON を含め、不正な値はすべて ErrValidation。
func (d Definition) ParseValue(raw json.RawMessage, isMember func(user.ID) bool, current Value, hasCurrent bool) (Value, error) {
	v, err := d.DecodeStored(raw)
	if err != nil {
		return Value{}, err
	}
	var keep []OptionID
	var keepPeople []user.ID
	if hasCurrent && current.typ == d.Type {
		keep, keepPeople = current.options, current.people
	}
	switch {
	case d.Type.IsText():
		if utf8.RuneCountInString(v.text) > maxTextLength {
			return Value{}, fmt.Errorf("%w: text must be at most %d characters", domain.ErrValidation, maxTextLength)
		}
	case d.Type.IsNumber():
		if math.IsInf(v.number, 0) || math.IsNaN(v.number) {
			return Value{}, fmt.Errorf("%w: number must be finite", domain.ErrValidation)
		}
	case d.Type.IsSingleSelect(), d.Type.IsMultiSelect():
		if err := d.checkOptions(v.options, keep); err != nil {
			return Value{}, err
		}
	case d.Type.IsPerson():
		if err := checkPeople(v.people, keepPeople, isMember); err != nil {
			return Value{}, err
		}
	case d.Type.IsURL():
		if utf8.RuneCountInString(v.text) > maxTextLength {
			return Value{}, fmt.Errorf("%w: url must be at most %d characters", domain.ErrValidation, maxTextLength)
		}
		u, err := url.Parse(v.text)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Value{}, fmt.Errorf("%w: url must be an absolute http or https url", domain.ErrValidation)
		}
	}
	return v, nil
}

// DecodeStored は保存済みの値 raw を、この定義の型の JSON の形としてだけ読む(文字列・数・日付・真偽値、選択肢と人は
// ID の文字列)。選択肢の有無・アーカイブ、人の所属、長さは見ない。保存した後で選択肢がアーカイブされた・人が
// ワークスペースから外れた値も、ParseValue の current として組み立てられるようにするため。形が違えば ErrValidation。
func (d Definition) DecodeStored(raw json.RawMessage) (Value, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return Value{}, fmt.Errorf("%w: property value must not be null", domain.ErrValidation)
	}
	v := Value{typ: d.Type}
	switch {
	case d.Type.IsText(), d.Type.IsURL():
		if err := decode(raw, &v.text); err != nil {
			return Value{}, err
		}
	case d.Type.IsNumber():
		if err := decode(raw, &v.number); err != nil {
			return Value{}, err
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
		opts, err := parseOptionIDs([]string{s})
		if err != nil {
			return Value{}, err
		}
		v.options = opts
	case d.Type.IsMultiSelect():
		var ss []string
		if err := decode(raw, &ss); err != nil {
			return Value{}, err
		}
		opts, err := parseOptionIDs(ss)
		if err != nil {
			return Value{}, err
		}
		v.options = opts
	case d.Type.IsPerson():
		var ss []string
		if err := decode(raw, &ss); err != nil {
			return Value{}, err
		}
		v.people = make([]user.ID, 0, len(ss))
		for _, s := range ss {
			id, err := user.ParseID(s)
			if err != nil {
				return Value{}, fmt.Errorf("%w: unknown user", domain.ErrValidation)
			}
			v.people = append(v.people, id)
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

// parseOptionIDs は選択肢の ID の文字列を読む。ID の形でなければ、無い選択肢と同じ unknown option。
func parseOptionIDs(raw []string) ([]OptionID, error) {
	out := make([]OptionID, 0, len(raw))
	for _, s := range raw {
		id, err := ParseOptionID(s)
		if err != nil {
			return nil, fmt.Errorf("%w: unknown option", domain.ErrValidation)
		}
		out = append(out, id)
	}
	return out, nil
}

// checkOptions は重複・この定義に無い選択肢を ErrValidation にする。アーカイブ済みの選択肢は keep(今の値)に
// 含まれるときだけ通す。
func (d Definition) checkOptions(ids, keep []OptionID) error {
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return fmt.Errorf("%w: duplicate option", domain.ErrValidation)
		}
		j := slices.IndexFunc(d.Options, func(o Option) bool { return o.ID == id })
		if j < 0 {
			return fmt.Errorf("%w: unknown option", domain.ErrValidation)
		}
		if d.Options[j].Archived && !slices.Contains(keep, id) {
			return fmt.Errorf("%w: option is archived", domain.ErrValidation)
		}
	}
	return nil
}

// checkPeople は重複・メンバーでない人を ErrValidation にする。keep(今の値)に含まれる人はメンバーかを確かめずに通す。
func checkPeople(ids, keep []user.ID, isMember func(user.ID) bool) error {
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return fmt.Errorf("%w: duplicate user", domain.ErrValidation)
		}
		if !slices.Contains(keep, id) && !isMember(id) {
			return fmt.Errorf("%w: unknown user", domain.ErrValidation)
		}
	}
	return nil
}

func decode(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: invalid property value", domain.ErrValidation)
	}
	return nil
}

// Hashed は text・url の値を、値の SHA-256 の 16 進に置き換えた値を返す。空の値は空のまま(値なしと同じく空と
// 判定できるように)にする。ほかの型の値と、置き換え済みの値はそのまま返す。出来事の写しに 2000 字までの文字を生で
// 載せない(NATS の 1 件の上限を超えさせない)ためのもの。置き換えた値どうしは、元の値が同じときだけ等しい。値は
// ParseValue・DecodeStored が JSON から読んだ文字列(正しい UTF-8)なので、JSON に戻して比べたときと同じ結果になる。
// 鍵の無い SHA-256 で、目的は大きさを減らすことで秘匿ではない(短い値や推測できる値は総当たりで元に戻せる)。
func (v Value) Hashed() Value {
	if v.hashed || (!v.typ.IsText() && !v.typ.IsURL()) {
		return v
	}
	v.hashed = true
	if v.text != "" {
		sum := sha256.Sum256([]byte(v.text))
		v.text = hex.EncodeToString(sum[:])
	}
	return v
}

// IsHashed は Hashed で置き換えた値かを返す。
func (v Value) IsHashed() bool {
	return v.hashed
}

// DecodeHashed は Hashed で置き換えた値の JSON(空か、SHA-256 の小文字の 16 進の文字列)を読む。text・url 以外の型と、
// 形が違えば ErrValidation。
func (d Definition) DecodeHashed(raw json.RawMessage) (Value, error) {
	if !d.Type.IsText() && !d.Type.IsURL() {
		return Value{}, fmt.Errorf("%w: only text and url values are hashed", domain.ErrValidation)
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return Value{}, fmt.Errorf("%w: property value must not be null", domain.ErrValidation)
	}
	var s string
	if err := decode(raw, &s); err != nil {
		return Value{}, err
	}
	if s != "" {
		b, err := hex.DecodeString(s)
		if err != nil || len(b) != sha256.Size || hex.EncodeToString(b) != s {
			return Value{}, fmt.Errorf("%w: invalid hashed property value", domain.ErrValidation)
		}
	}
	return Value{typ: d.Type, text: s, hashed: true}, nil
}

// Type は値の型を返す。保存した値を DecodeStored で読み戻すときに使う。
func (v Value) Type() Type {
	return v.typ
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
