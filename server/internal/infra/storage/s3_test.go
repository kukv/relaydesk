package storage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/storage"
)

// compose.yml と同じ Garage イメージ。
const garageImage = "dxflrs/garage:v2.6.0@sha256:4b5a318fc9fe2fbec5d3af590eeafe05d83492e6411266fa0b9e215c20264013"

// docker/garage.toml と docker/garage-init.sh と同じ開発用の値。
const (
	garageAdminToken = "localadmintoken"
	garageBucket     = "relaydesk-attachments"
	garageAccessKey  = "GKdeadbeefdeadbeefdeadbeef"
	garageSecretKey  = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
)

var (
	once     sync.Once
	endpoint string
	initErr  error
)

// garageEndpoint はテストバイナリで共有する Garage の S3 API の URL を返す。コンテナは最初の呼び出しで 1 度だけ起動し、
// docker/garage-init.sh と同じ手順で layout・バケット・固定キーを用意する。
func garageEndpoint(t *testing.T) string {
	t.Helper()
	once.Do(func() { endpoint, initErr = startGarage() })
	if initErr != nil {
		t.Fatalf("storage: %v", initErr)
	}
	return endpoint
}

func startGarage() (string, error) {
	ctx := context.Background()
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        garageImage,
			ExposedPorts: []string{"3900/tcp", "3903/tcp"},
			Files: []testcontainers.ContainerFile{{
				HostFilePath:      "../../../../docker/garage.toml",
				ContainerFilePath: "/etc/garage.toml",
				FileMode:          0o644,
			}},
			WaitingFor: wait.ForListeningPort("3903/tcp").WithStartupTimeout(time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return "", fmt.Errorf("start garage container: %w", err)
	}
	host, err := ctr.Host(ctx)
	if err != nil {
		return "", err
	}
	s3Port, err := ctr.MappedPort(ctx, "3900/tcp")
	if err != nil {
		return "", err
	}
	adminPort, err := ctr.MappedPort(ctx, "3903/tcp")
	if err != nil {
		return "", err
	}
	if err := setupGarage(fmt.Sprintf("http://%s:%s", host, adminPort.Port())); err != nil {
		return "", err
	}
	return fmt.Sprintf("http://%s:%s", host, s3Port.Port()), nil
}

// garageAPI は Garage の admin API を叩く。結果の JSON を out に読む(nil なら捨てる)。
func garageAPI(adminURL, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, adminURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+garageAdminToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: status %d: %s", method, path, resp.StatusCode, data)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// retry は Garage の起動直後・layout の適用直後の一時的な失敗を短く待って再試行する。
func retry(what string, fn func() error) error {
	var err error
	for range 30 {
		if err = fn(); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func setupGarage(adminURL string) error {
	var status struct {
		Nodes []struct {
			ID string `json:"id"`
		} `json:"nodes"`
	}
	if err := retry("garage status", func() error {
		if err := garageAPI(adminURL, http.MethodGet, "/v2/GetClusterStatus", nil, &status); err != nil {
			return err
		}
		if len(status.Nodes) == 0 {
			return fmt.Errorf("no nodes yet")
		}
		return nil
	}); err != nil {
		return err
	}

	var layout struct {
		Version int `json:"version"`
	}
	if err := garageAPI(adminURL, http.MethodGet, "/v2/GetClusterLayout", nil, &layout); err != nil {
		return err
	}
	roles := map[string]any{"roles": []map[string]any{
		{"id": status.Nodes[0].ID, "zone": "dc1", "capacity": 1000000000, "tags": []string{}},
	}}
	if err := garageAPI(adminURL, http.MethodPost, "/v2/UpdateClusterLayout", roles, nil); err != nil {
		return err
	}
	if err := garageAPI(adminURL, http.MethodPost, "/v2/ApplyClusterLayout", map[string]any{"version": layout.Version + 1}, nil); err != nil {
		return err
	}

	var bucket struct {
		ID string `json:"id"`
	}
	if err := retry("create bucket", func() error {
		return garageAPI(adminURL, http.MethodPost, "/v2/CreateBucket", map[string]any{"globalAlias": garageBucket}, &bucket)
	}); err != nil {
		return err
	}
	key := map[string]any{"accessKeyId": garageAccessKey, "secretAccessKey": garageSecretKey, "name": "relaydesk-key"}
	if err := garageAPI(adminURL, http.MethodPost, "/v2/ImportKey", key, nil); err != nil {
		return err
	}
	allow := map[string]any{
		"bucketId":    bucket.ID,
		"accessKeyId": garageAccessKey,
		"permissions": map[string]bool{"read": true, "write": true, "owner": true},
	}
	return garageAPI(adminURL, http.MethodPost, "/v2/AllowBucketKey", allow, nil)
}

func newS3(t *testing.T) *storage.S3 {
	t.Helper()
	ep := garageEndpoint(t)
	st, err := storage.NewS3(config.StorageConfig{
		Endpoint:       ep,
		PublicEndpoint: ep,
		Region:         "garage",
		Bucket:         garageBucket,
		AccessKey:      garageAccessKey,
		SecretKey:      garageSecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func newKey() attachment.ObjectKey {
	return attachment.KeyOf(workspace.NewID(), attachment.NewID())
}

// put は data を保存する。layout の適用直後は書き込みが一時的に失敗することがあるので、短く再試行する。
func put(t *testing.T, st *storage.S3, key attachment.ObjectKey, data []byte, rawCT string) {
	t.Helper()
	size, err := attachment.NewSize(int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := attachment.NewContentType(rawCT)
	if err != nil {
		t.Fatal(err)
	}
	if err := retry("put", func() error {
		return st.Put(context.Background(), key, bytes.NewReader(data), size, ct)
	}); err != nil {
		t.Fatal(err)
	}
}

func fileName(t *testing.T, raw string) attachment.FileName {
	t.Helper()
	n, err := attachment.NewFileName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func get(t *testing.T, u string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func TestS3_PutAndPresignedGet(t *testing.T) {
	st := newS3(t)
	key := newKey()
	data := []byte("<html>中身</html>")
	put(t, st, key, data, "text/html; charset=utf-8")

	const name = `設計"書" 第1版; v=2.html`
	u, err := st.PresignGet(context.Background(), key, fileName(t, name), false)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(u.ExpiresAt); d < 4*time.Minute || d > 5*time.Minute {
		t.Errorf("有効期限は 5 分のはず: あと %v", d)
	}
	resp, body := get(t, u.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	if !bytes.Equal(body, data) {
		t.Errorf("取得したバイト列が違う: %q", body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	cd := resp.Header.Get("Content-Disposition")
	disp, params, err := mime.ParseMediaType(cd)
	if err != nil {
		t.Fatalf("Content-Disposition %q を読めない: %v", cd, err)
	}
	if disp != "attachment" {
		t.Errorf("HTML は attachment で返すはず: %q", cd)
	}
	if params["filename"] != name {
		t.Errorf("名前が壊れた: %q (Content-Disposition %q)", params["filename"], cd)
	}
}

func TestS3_InlineImage(t *testing.T) {
	st := newS3(t)
	key := newKey()
	data := []byte("\x89PNG\r\n\x1a\nfake")
	put(t, st, key, data, "image/png")

	u, err := st.PresignGet(context.Background(), key, fileName(t, "図.png"), true)
	if err != nil {
		t.Fatal(err)
	}
	resp, body := get(t, u.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	disp, _, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if err != nil || disp != "inline" {
		t.Errorf("Content-Disposition = %q, want inline", resp.Header.Get("Content-Disposition"))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestS3_DeleteThenGetIs404(t *testing.T) {
	st := newS3(t)
	key := newKey()
	put(t, st, key, []byte("x"), "text/plain")

	if err := st.Delete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	u, err := st.PresignGet(context.Background(), key, fileName(t, "x.txt"), false)
	if err != nil {
		t.Fatal(err)
	}
	if resp, body := get(t, u.URL); resp.StatusCode != http.StatusNotFound {
		t.Errorf("消した後は 404 のはず: status = %d: %s", resp.StatusCode, body)
	}
}

func TestS3_DeleteMissingSucceeds(t *testing.T) {
	st := newS3(t)
	if err := st.Delete(context.Background(), newKey()); err != nil {
		t.Errorf("無いオブジェクトの削除は成功するはず: %v", err)
	}
}

func TestS3_PresignUsesPublicEndpoint(t *testing.T) {
	// 署名はローカルで作るので、接続先が無くても URL を作れる。取得はしない。
	st, err := storage.NewS3(config.StorageConfig{
		Endpoint:       "http://garage:3900",
		PublicEndpoint: "https://files.example:8443",
		Region:         "garage",
		Bucket:         garageBucket,
		AccessKey:      garageAccessKey,
		SecretKey:      garageSecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	key := newKey()
	got, err := st.PresignGet(context.Background(), key, fileName(t, "a.txt"), false)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "files.example:8443" {
		t.Errorf("PublicEndpoint のホストで作るはず: %s", got.URL)
	}
	if want := "/" + garageBucket + "/" + key.String(); u.Path != want {
		t.Errorf("path-style のはず: path = %q, want %q", u.Path, want)
	}
}
