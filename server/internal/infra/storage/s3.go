// Package storage は添付の中身を S3 互換のオブジェクトストレージ(Garage など)に置く。
package storage

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
)

const presignExpiry = 5 * time.Minute

// S3 は添付の中身を S3 互換のオブジェクトストレージに置く。
type S3 struct {
	client  *s3.Client
	presign *s3.PresignClient
	bucket  string
}

var _ appattachment.Storage = (*S3)(nil)

// NewS3 は path-style・静的な資格情報のクライアントを作る。presigned URL はブラウザから届く PublicEndpoint で
// 署名する必要があるので(署名にホスト名が入る)、presign 用のクライアントは別に作る。バケットは作らない。
func NewS3(cfg config.StorageConfig) (*S3, error) {
	newClient := func(endpoint string) *s3.Client {
		return s3.New(s3.Options{
			Region:       cfg.Region,
			BaseEndpoint: aws.String(endpoint),
			UsePathStyle: true,
			Credentials:  credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		})
	}
	return &S3{
		client:  newClient(cfg.Endpoint),
		presign: s3.NewPresignClient(newClient(cfg.PublicEndpoint)),
		bucket:  cfg.Bucket,
	}, nil
}

func (s *S3) Put(ctx context.Context, key attachment.ObjectKey, r io.ReadSeeker, size attachment.Size, ct attachment.ContentType) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key.String()),
		Body:          r,
		ContentLength: aws.Int64(size.Int64()),
		ContentType:   aws.String(ct.String()),
	})
	if err != nil {
		return fmt.Errorf("put object: %w", err)
	}
	return nil
}

// Delete は key のオブジェクトを消す。S3 の DeleteObject は無いキーでも成功を返す。
func (s *S3) Delete(ctx context.Context, key attachment.ObjectKey) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key.String()),
	})
	if err != nil {
		return fmt.Errorf("delete object: %w", err)
	}
	return nil
}

// PresignGet は 5 分有効の GET の URL を作る。応答の Content-Disposition は URL に入れて署名する。
func (s *S3) PresignGet(ctx context.Context, key attachment.ObjectKey, name attachment.FileName, inline bool) (appattachment.DownloadURL, error) {
	expiresAt := time.Now().Add(presignExpiry)
	req, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket:                     aws.String(s.bucket),
		Key:                        aws.String(key.String()),
		ResponseContentDisposition: aws.String(contentDisposition(name, inline)),
	}, s3.WithPresignExpires(presignExpiry))
	if err != nil {
		return appattachment.DownloadURL{}, fmt.Errorf("presign get object: %w", err)
	}
	return appattachment.DownloadURL{URL: req.URL, ExpiresAt: expiresAt}, nil
}

// contentDisposition は inline か、名前付きの attachment を返す。名前は ASCII に落とした filename(古いブラウザ向け)と、
// RFC 5987 で percent-encode した filename* の両方に入れる。
func contentDisposition(name attachment.FileName, inline bool) string {
	if inline {
		return "inline"
	}
	return `attachment; filename="` + asciiFileName(name.String()) + `"; filename*=UTF-8''` + percentEncode(name.String())
}

// asciiFileName は表示できる ASCII 以外を `_` に替え、引用符の中で意味を持つ `"` と `\` を除く。
func asciiFileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
		case r < 0x20 || r > 0x7e:
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// percentEncode は RFC 3986 の unreserved(英数字と `-._~`)以外のバイトをすべて %XX にする。
func percentEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}
	return b.String()
}
