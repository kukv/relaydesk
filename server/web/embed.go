// Package web は SPA のビルド成果物(web/dist)をバイナリに埋め込む。
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS は dist のルートを返す。
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // "dist" は embed 済みなので到達しない
	}
	return sub
}
