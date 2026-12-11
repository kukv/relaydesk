// Package domain は全コンテキストで共有するドメインエラーを定義する。
package domain

import "errors"

var (
	ErrNotFound   = errors.New("not found")
	ErrValidation = errors.New("validation failed")
	ErrConflict   = errors.New("conflict")
	ErrForbidden  = errors.New("forbidden")
	// ErrUnauthenticated は資格情報(トークン)が欠落・不正で認証できないことを表す。
	ErrUnauthenticated = errors.New("unauthenticated")
)
