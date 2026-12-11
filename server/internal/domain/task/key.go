package task

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

// numberPattern は先頭が 0 でない 10 進の数字だけを通す。"+42" や "042" を同じ番号として読まず、
// String() と往復できる形だけを受け付ける。
var numberPattern = regexp.MustCompile(`^[1-9][0-9]*$`)

// Number はプロジェクトの中のタスクの連番。1 以上。
type Number struct {
	v int
}

func NewNumber(n int) (Number, error) {
	if n < 1 {
		return Number{}, fmt.Errorf("%w: task number must be at least 1", domain.ErrValidation)
	}
	return Number{v: n}, nil
}

func (n Number) Int() int {
	return n.v
}

// Key は人が読むタスクの ID(TM-42)。プロジェクトのキーと連番の組。
type Key struct {
	project project.Key
	number  Number
}

func NewKey(p project.Key, n Number) Key {
	return Key{project: p, number: n}
}

// ParseKey は "TM-42" の形のキーを検証して返す。プロジェクトのキーの形でない・番号が 1 以上の
// 10 進数でない(先頭の 0 や符号を含む)ときは ErrValidation。
func ParseKey(raw string) (Key, error) {
	prefix, num, ok := strings.Cut(raw, "-")
	if !ok || !numberPattern.MatchString(num) {
		return Key{}, fmt.Errorf("%w: task key must look like TM-42", domain.ErrValidation)
	}
	pk, err := project.NewKey(prefix)
	if err != nil {
		return Key{}, err
	}
	v, err := strconv.Atoi(num)
	if err != nil {
		return Key{}, fmt.Errorf("%w: task key must look like TM-42", domain.ErrValidation)
	}
	n, err := NewNumber(v)
	if err != nil {
		return Key{}, err
	}
	return NewKey(pk, n), nil
}

func (k Key) Project() project.Key { return k.project }
func (k Key) Number() Number       { return k.number }

func (k Key) String() string {
	return k.project.String() + "-" + strconv.Itoa(k.number.v)
}
