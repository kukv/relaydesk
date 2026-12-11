// Package api は api/openapi.yaml から生成した HTTP 契約(型・Gin ルータ・strict ハンドラ)を提供する。
package api

//go:generate go tool oapi-codegen -config oapi-codegen.yaml ../../../../api/openapi.yaml
