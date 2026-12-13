package github

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// keyPattern はタスク ID の形。前後の境界は ExtractKeys で確かめる(Go の正規表現は先読みを持たない)。
var keyPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]{1,9}-[1-9][0-9]*`)

// MaxLinkedTasks は 1 つのプルリクエストを自動で紐づけるタスクの数の上限。本文に大量のキーを書いた PR で、
// 多くのタスクを一度に紐づけて動かせないようにする。
const MaxLinkedTasks = 10

// ExtractKeys は文章からタスク ID(TM-42)を探す。前が英数字でない位置から始まるものだけを取り、
// 番号は先頭が 0 でない数字の連なり全体とする(TM-420 は TM-420、TM-042 は取らない)。大文字にして
// task.ParseKey を通し、重複は除いて出てきた順に、MaxLinkedTasks 件まで返す。
func ExtractKeys(texts ...string) []task.Key {
	keys := []task.Key{}
	seen := map[string]bool{}
	for _, text := range texts {
		for _, loc := range keyPattern.FindAllStringIndex(text, -1) {
			if loc[0] > 0 && isAlnum(text[loc[0]-1]) {
				continue
			}
			k, err := task.ParseKey(strings.ToUpper(text[loc[0]:loc[1]]))
			if err != nil || seen[k.String()] {
				continue
			}
			seen[k.String()] = true
			keys = append(keys, k)
			if len(keys) == MaxLinkedTasks {
				return keys
			}
		}
	}
	return keys
}

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// LinkKind はプルリクエストとタスクの紐づけの種類。
type LinkKind string

const (
	// LinkCloses はマージでタスクを動かす紐づけ(既定)。
	LinkCloses LinkKind = "closes"
	// LinkRefs は参照だけの紐づけ。マージしてもタスクの状態を動かさない。
	LinkRefs LinkKind = "refs"
)

// ParseLinkKind は紐づけの種類を検証する。空は LinkCloses。
func ParseLinkKind(s string) (LinkKind, error) {
	switch k := LinkKind(s); k {
	case "":
		return LinkCloses, nil
	case LinkCloses, LinkRefs:
		return k, nil
	}
	return "", fmt.Errorf("%w: unknown link kind %q", domain.ErrValidation, s)
}

func (k LinkKind) IsRefs() bool { return k == LinkRefs }

func (k LinkKind) IsCloses() bool { return k == LinkCloses }

// KeyRef は文章から見つけたタスク ID と、その紐づけの種類。
type KeyRef struct {
	Key  task.Key
	Kind LinkKind
}

// refWordPattern は参照の言葉。直後(コロンと空白は許す)にキーが続くとき、そのキーは参照になる。
// 複数語の言葉は、語の間に空白とタブをいくつ置いてもよい(改行はまたがない)。
var refWordPattern = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])(refs|references|related[ \t]+to|relates[ \t]+to|part[ \t]+of)\s*:?\s*`)

// refSepPattern は参照のキーの間の区切り(カンマ・読点・空白とタブ)。改行は参照の並びを終える。
var refSepPattern = regexp.MustCompile(`^([ \t]*[,、][ \t]*|[ \t]+)`)

// refLinkTargetPattern は Markdown のリンクの閉じ(`](…)` または `]`)。行をまたがない。
var refLinkTargetPattern = regexp.MustCompile(`^\](\([^)\n]*\))?`)

// refStarts は text の中で、参照の言葉に続くキーの開始位置を返す。キーはコード(`KEY`)やリンク([KEY](…))で
// 囲んでもよく、リンク先に書いたキーも参照にする。
func refStarts(text string) map[int]bool {
	starts := map[int]bool{}
	for _, w := range refWordPattern.FindAllStringIndex(text, -1) {
		pos := w[1]
		for {
			opener := byte(0)
			if pos < len(text) && (text[pos] == '`' || text[pos] == '[') {
				opener = text[pos]
				pos++
			}
			loc := keyPattern.FindStringIndex(text[pos:])
			if loc == nil || loc[0] != 0 {
				break
			}
			starts[pos] = true
			pos += loc[1]
			switch {
			case opener == '`' && pos < len(text) && text[pos] == '`':
				pos++
			case opener == '[':
				if c := refLinkTargetPattern.FindStringIndex(text[pos:]); c != nil {
					for _, k := range keyPattern.FindAllStringIndex(text[pos:pos+c[1]], -1) {
						starts[pos+k[0]] = true
					}
					pos += c[1]
				}
			}
			sep := refSepPattern.FindStringIndex(text[pos:])
			if sep == nil {
				break
			}
			pos += sep[1]
		}
	}
	return starts
}

// ClassifyKeys は ExtractKeys(title, headRef, body) と同じキーを同じ順で返し、紐づけの種類をつける。
// タイトルと本文で参照の言葉(Refs・Related to など)の直後に並ぶキーは参照、それ以外は閉じる。
// 同じキーが複数の場所に出るときは閉じるが勝ち。ブランチ名のキーは常に閉じる。MaxLinkedTasks 件に達した後も
// 走査は続けるが、すでに集めたキーの種類を閉じるに直すためだけで、新しいキーは足さない。
func ClassifyKeys(title, headRef, body string) []KeyRef {
	texts := []struct {
		text   string
		branch bool
	}{{title, false}, {headRef, true}, {body, false}}
	refs := []KeyRef{}
	index := map[string]int{}
	for _, t := range texts {
		var starts map[int]bool
		if !t.branch {
			starts = refStarts(t.text)
		}
		for _, loc := range keyPattern.FindAllStringIndex(t.text, -1) {
			if loc[0] > 0 && isAlnum(t.text[loc[0]-1]) {
				continue
			}
			k, err := task.ParseKey(strings.ToUpper(t.text[loc[0]:loc[1]]))
			if err != nil {
				continue
			}
			kind := LinkCloses
			if starts[loc[0]] {
				kind = LinkRefs
			}
			if i, ok := index[k.String()]; ok {
				if kind == LinkCloses {
					refs[i].Kind = LinkCloses
				}
				continue
			}
			if len(refs) == MaxLinkedTasks {
				continue
			}
			index[k.String()] = len(refs)
			refs = append(refs, KeyRef{Key: k, Kind: kind})
		}
	}
	return refs
}
