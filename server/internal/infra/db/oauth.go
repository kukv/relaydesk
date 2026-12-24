package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// oauthClientRow は動的に登録した公開クライアント。redirect_uris は文字列の JSON 配列。
type oauthClientRow struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	Name         string    `gorm:"type:text;not null"`
	RedirectURIs []byte    `gorm:"type:jsonb;not null"`
	CreatedAt    time.Time
	// FirstConnectedAt は最初に承認(接続)された日時。NULL なら一度も接続されていない(掃除の対象になりうる)。
	FirstConnectedAt *time.Time
}

func (oauthClientRow) TableName() string { return "oauth_clients" }

// oauthRequestRow は認可の申請(10 分・1 回限り)。承認・拒否で消す。
type oauthRequestRow struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	ClientID      uuid.UUID `gorm:"type:uuid;not null"`
	RedirectURI   string    `gorm:"type:text;not null"`
	CodeChallenge string    `gorm:"type:text;not null"`
	State         string    `gorm:"type:text;not null"`
	ExpiresAt     time.Time `gorm:"not null;index:idx_oauth_requests_expires"`
}

func (oauthRequestRow) TableName() string { return "oauth_requests" }

// oauthConnectionRow は接続(利用者 × クライアントで 1 つ)。
type oauthConnectionRow struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID   uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_oauth_connections_user_client,priority:1"`
	ClientID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_oauth_connections_user_client,priority:2"`
	// ConnectedAt は接続を作った日時(Service が注入した now)。
	ConnectedAt time.Time `gorm:"not null"`
	// LastUsedAt はアクセストークンで最後に認証した日時。NULL なら未使用。
	LastUsedAt *time.Time
}

func (oauthConnectionRow) TableName() string { return "oauth_connections" }

// oauthCodeRow は認可コード。hash は SHA-256 で、平文は置かない。使った後も再使用を見つけるために used_at を付けて残す。
type oauthCodeRow struct {
	Hash          []byte    `gorm:"type:bytea;primaryKey"`
	ConnectionID  uuid.UUID `gorm:"type:uuid;not null;index:idx_oauth_codes_connection"`
	RedirectURI   string    `gorm:"type:text;not null"`
	CodeChallenge string    `gorm:"type:text;not null"`
	ExpiresAt     time.Time `gorm:"not null"`
	UsedAt        *time.Time
}

func (oauthCodeRow) TableName() string { return "oauth_codes" }

// oauthTokenRow はアクセストークン・リフレッシュトークン。hash は SHA-256 で、平文は置かない。used_at はリフレッシュに
// 使ったリフレッシュトークンの印(再使用を見つけるために残す)。
type oauthTokenRow struct {
	Hash         []byte    `gorm:"type:bytea;primaryKey"`
	ConnectionID uuid.UUID `gorm:"type:uuid;not null;index:idx_oauth_tokens_connection"`
	Kind         string    `gorm:"type:text;not null"`
	ExpiresAt    time.Time `gorm:"not null"`
	UsedAt       *time.Time
	CreatedAt    time.Time
}

func (oauthTokenRow) TableName() string { return "oauth_tokens" }

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// OAuthRepository は appoauth.Repository の実装。
type OAuthRepository struct{ DB *gorm.DB }

func NewOAuthRepository(db *gorm.DB) *OAuthRepository {
	return &OAuthRepository{DB: db}
}

func (r *OAuthRepository) CreateClient(ctx context.Context, c oauth.Client) error {
	uris := make([]string, len(c.RedirectURIs))
	for i, u := range c.RedirectURIs {
		uris[i] = u.String()
	}
	b, err := json.Marshal(uris)
	if err != nil {
		return fmt.Errorf("marshal redirect uris: %w", err)
	}
	if err := conn(ctx, r.DB).Create(&oauthClientRow{ID: uuid.UUID(c.ID), Name: c.Name.String(), RedirectURIs: b}).Error; err != nil {
		return fmt.Errorf("create oauth client: %w", err)
	}
	return nil
}

func (r *OAuthRepository) FindClient(ctx context.Context, id oauth.ClientID) (oauth.Client, error) {
	var row oauthClientRow
	err := conn(ctx, r.DB).Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauth.Client{}, fmt.Errorf("%w: oauth client", domain.ErrNotFound)
	}
	if err != nil {
		return oauth.Client{}, fmt.Errorf("find oauth client: %w", err)
	}
	name, err := oauth.NewClientName(row.Name)
	if err != nil {
		return oauth.Client{}, fmt.Errorf("corrupt oauth client %s: %v", row.ID, err)
	}
	var raws []string
	if err := json.Unmarshal(row.RedirectURIs, &raws); err != nil {
		return oauth.Client{}, fmt.Errorf("corrupt oauth client %s: %v", row.ID, err)
	}
	uris := make([]oauth.RedirectURI, len(raws))
	for i, raw := range raws {
		if uris[i], err = oauth.NewRedirectURI(raw); err != nil {
			return oauth.Client{}, fmt.Errorf("corrupt oauth client %s: %v", row.ID, err)
		}
	}
	return oauth.Client{ID: oauth.ClientID(row.ID), Name: name, RedirectURIs: uris}, nil
}

// MarkClientConnected は行が残っていれば必ず UPDATE して(行のロックを取り、掃除の DELETE と直列にする)、
// first_connected_at が NULL のときだけ at にする。0 行なら ErrNotFound。
func (r *OAuthRepository) MarkClientConnected(ctx context.Context, id oauth.ClientID, at time.Time) error {
	res := conn(ctx, r.DB).Model(&oauthClientRow{}).Where("id = ?", uuid.UUID(id)).
		Update("first_connected_at", gorm.Expr("COALESCE(first_connected_at, ?)", at))
	if res.Error != nil {
		return fmt.Errorf("mark oauth client connected: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: oauth client", domain.ErrNotFound)
	}
	return nil
}

func (r *OAuthRepository) CreateRequest(ctx context.Context, req oauth.Request) error {
	row := oauthRequestRow{
		ID: uuid.UUID(req.ID), ClientID: uuid.UUID(req.Client), RedirectURI: req.RedirectURI.String(),
		CodeChallenge: req.CodeChallenge.String(), State: req.State, ExpiresAt: req.ExpiresAt,
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("create oauth request: %w", err)
	}
	return nil
}

func (row oauthRequestRow) toDomain() (oauth.Request, error) {
	redirect, err := oauth.NewRedirectURI(row.RedirectURI)
	if err != nil {
		return oauth.Request{}, fmt.Errorf("corrupt oauth request %s: %v", row.ID, err)
	}
	challenge, err := oauth.NewCodeChallenge(row.CodeChallenge)
	if err != nil {
		return oauth.Request{}, fmt.Errorf("corrupt oauth request %s: %v", row.ID, err)
	}
	return oauth.Request{
		ID: oauth.RequestID(row.ID), Client: oauth.ClientID(row.ClientID), RedirectURI: redirect, CodeChallenge: challenge,
		State: row.State, ExpiresAt: row.ExpiresAt,
	}, nil
}

func (r *OAuthRepository) FindRequest(ctx context.Context, id oauth.RequestID) (oauth.Request, error) {
	var row oauthRequestRow
	err := conn(ctx, r.DB).Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauth.Request{}, fmt.Errorf("%w: authorization request", domain.ErrNotFound)
	}
	if err != nil {
		return oauth.Request{}, fmt.Errorf("find oauth request: %w", err)
	}
	return row.toDomain()
}

// TakeRequest は DELETE ... RETURNING で消して読む。同時に 2 つが取りに来ても、消せたほうだけが申請を得る。
func (r *OAuthRepository) TakeRequest(ctx context.Context, id oauth.RequestID) (oauth.Request, error) {
	var rows []oauthRequestRow
	if err := conn(ctx, r.DB).Clauses(clause.Returning{}).Where("id = ?", uuid.UUID(id)).Delete(&rows).Error; err != nil {
		return oauth.Request{}, fmt.Errorf("take oauth request: %w", err)
	}
	if len(rows) == 0 {
		return oauth.Request{}, fmt.Errorf("%w: authorization request", domain.ErrNotFound)
	}
	return rows[0].toDomain()
}

func (row oauthConnectionRow) toDomain() oauth.Connection {
	return oauth.Connection{
		ID: oauth.ConnectionID(row.ID), User: user.ID(row.UserID), Client: oauth.ClientID(row.ClientID),
		ConnectedAt: row.ConnectedAt, LastUsedAt: timeOrZero(row.LastUsedAt),
	}
}

// EnsureConnection は INSERT ... ON CONFLICT DO NOTHING で足してから(一意制約違反でトランザクションを中断させないため)、
// 利用者 × クライアントの行を FOR UPDATE で読む。既存の行を掃除(purgeDeadConnections)が押さえていると、その削除の
// コミットを待った後に行が無くなっているので、もう一度足してから読み直す(掃除は SKIP LOCKED で、押さえ直した行は消さない)。
func (r *OAuthRepository) EnsureConnection(ctx context.Context, c oauth.Connection) (oauth.Connection, error) {
	db := conn(ctx, r.DB)
	row := oauthConnectionRow{
		ID: uuid.UUID(c.ID), UserID: uuid.UUID(c.User), ClientID: uuid.UUID(c.Client), ConnectedAt: c.ConnectedAt,
		LastUsedAt: timePtr(c.LastUsedAt),
	}
	for attempt := 0; ; attempt++ {
		if err := db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "user_id"}, {Name: "client_id"}}, DoNothing: true,
		}).Create(&row).Error; err != nil {
			return oauth.Connection{}, fmt.Errorf("ensure oauth connection: %w", err)
		}
		var got oauthConnectionRow
		err := db.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND client_id = ?", uuid.UUID(c.User), uuid.UUID(c.Client)).Take(&got).Error
		if errors.Is(err, gorm.ErrRecordNotFound) && attempt == 0 {
			continue
		}
		if err != nil {
			return oauth.Connection{}, fmt.Errorf("lock oauth connection: %w", err)
		}
		return got.toDomain(), nil
	}
}

func (r *OAuthRepository) findConnection(db *gorm.DB, id oauth.ConnectionID) (oauth.Connection, error) {
	var row oauthConnectionRow
	err := db.Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauth.Connection{}, fmt.Errorf("%w: oauth connection", domain.ErrNotFound)
	}
	if err != nil {
		return oauth.Connection{}, fmt.Errorf("find oauth connection: %w", err)
	}
	return row.toDomain(), nil
}

func (r *OAuthRepository) LockConnection(ctx context.Context, id oauth.ConnectionID) (oauth.Connection, error) {
	return r.findConnection(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), id)
}

func (r *OAuthRepository) FindConnection(ctx context.Context, id oauth.ConnectionID) (oauth.Connection, error) {
	return r.findConnection(conn(ctx, r.DB), id)
}

func (r *OAuthRepository) TouchConnection(ctx context.Context, c oauth.Connection) error {
	if err := conn(ctx, r.DB).Model(&oauthConnectionRow{}).Where("id = ?", uuid.UUID(c.ID)).
		Update("last_used_at", timePtr(c.LastUsedAt)).Error; err != nil {
		return fmt.Errorf("touch oauth connection: %w", err)
	}
	return nil
}

// deleteChildren は接続 ids のコードとトークンを消す。
func deleteChildren(db *gorm.DB, ids []uuid.UUID) error {
	if err := db.Where("connection_id IN ?", ids).Delete(&oauthCodeRow{}).Error; err != nil {
		return fmt.Errorf("delete oauth codes: %w", err)
	}
	if err := db.Where("connection_id IN ?", ids).Delete(&oauthTokenRow{}).Error; err != nil {
		return fmt.Errorf("delete oauth tokens: %w", err)
	}
	return nil
}

// DeleteConnection は接続の行を先に消して(押さえて)から、そのコードとトークンを消す。
func (r *OAuthRepository) DeleteConnection(ctx context.Context, id oauth.ConnectionID) error {
	db := conn(ctx, r.DB)
	res := db.Where("id = ?", uuid.UUID(id)).Delete(&oauthConnectionRow{})
	if res.Error != nil {
		return fmt.Errorf("delete oauth connection: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: oauth connection", domain.ErrNotFound)
	}
	return deleteChildren(db, []uuid.UUID{uuid.UUID(id)})
}

func (r *OAuthRepository) DeleteUserConnections(ctx context.Context, u user.ID) error {
	db := conn(ctx, r.DB)
	var ids []uuid.UUID
	if err := db.Model(&oauthConnectionRow{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ?", uuid.UUID(u)).Order("id").Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("lock user oauth connections: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := db.Where("id IN ?", ids).Delete(&oauthConnectionRow{}).Error; err != nil {
		return fmt.Errorf("delete user oauth connections: %w", err)
	}
	return deleteChildren(db, ids)
}

func (r *OAuthRepository) ListConnections(ctx context.Context, u user.ID) ([]oauth.ConnectionView, error) {
	var rows []struct {
		ID          uuid.UUID
		Name        string
		ConnectedAt time.Time
		LastUsedAt  *time.Time
	}
	if err := conn(ctx, r.DB).Table("oauth_connections c").
		Select("c.id, cl.name, c.connected_at, c.last_used_at").
		Joins("JOIN oauth_clients cl ON cl.id = c.client_id").
		Where("c.user_id = ?", uuid.UUID(u)).Order("c.connected_at, c.id").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list oauth connections: %w", err)
	}
	out := make([]oauth.ConnectionView, len(rows))
	for i, row := range rows {
		name, err := oauth.NewClientName(row.Name)
		if err != nil {
			return nil, fmt.Errorf("corrupt oauth connection %s: %v", row.ID, err)
		}
		out[i] = oauth.ConnectionView{
			ID: oauth.ConnectionID(row.ID), ClientName: name, ConnectedAt: row.ConnectedAt, LastUsedAt: timeOrZero(row.LastUsedAt),
		}
	}
	return out, nil
}

func (r *OAuthRepository) CreateCode(ctx context.Context, c oauth.Code) error {
	row := oauthCodeRow{
		Hash: c.Hash[:], ConnectionID: uuid.UUID(c.Connection), RedirectURI: c.RedirectURI.String(),
		CodeChallenge: c.Challenge.String(), ExpiresAt: c.ExpiresAt, UsedAt: timePtr(c.UsedAt),
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("create oauth code: %w", err)
	}
	return nil
}

func (r *OAuthRepository) FindCode(ctx context.Context, h oauth.SecretHash) (oauth.Code, error) {
	var row oauthCodeRow
	err := conn(ctx, r.DB).Where("hash = ?", h[:]).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauth.Code{}, fmt.Errorf("%w: oauth code", domain.ErrNotFound)
	}
	if err != nil {
		return oauth.Code{}, fmt.Errorf("find oauth code: %w", err)
	}
	hash, err := oauth.ParseSecretHash(row.Hash)
	if err != nil {
		return oauth.Code{}, fmt.Errorf("corrupt oauth code: %v", err)
	}
	redirect, err := oauth.NewRedirectURI(row.RedirectURI)
	if err != nil {
		return oauth.Code{}, fmt.Errorf("corrupt oauth code: %v", err)
	}
	challenge, err := oauth.NewCodeChallenge(row.CodeChallenge)
	if err != nil {
		return oauth.Code{}, fmt.Errorf("corrupt oauth code: %v", err)
	}
	return oauth.Code{
		Hash: hash, Connection: oauth.ConnectionID(row.ConnectionID), RedirectURI: redirect, Challenge: challenge,
		ExpiresAt: row.ExpiresAt, UsedAt: timeOrZero(row.UsedAt),
	}, nil
}

func (r *OAuthRepository) MarkCodeUsed(ctx context.Context, c oauth.Code) error {
	if err := conn(ctx, r.DB).Model(&oauthCodeRow{}).Where("hash = ?", c.Hash[:]).
		Update("used_at", timePtr(c.UsedAt)).Error; err != nil {
		return fmt.Errorf("mark oauth code used: %w", err)
	}
	return nil
}

func (r *OAuthRepository) CreateTokens(ctx context.Context, ts []oauth.Token) error {
	rows := make([]oauthTokenRow, len(ts))
	for i, t := range ts {
		rows[i] = oauthTokenRow{
			Hash: t.Hash[:], ConnectionID: uuid.UUID(t.Connection), Kind: string(t.Kind), ExpiresAt: t.ExpiresAt, UsedAt: timePtr(t.UsedAt),
		}
	}
	if err := conn(ctx, r.DB).Create(&rows).Error; err != nil {
		return fmt.Errorf("create oauth tokens: %w", err)
	}
	return nil
}

func (r *OAuthRepository) FindToken(ctx context.Context, h oauth.SecretHash) (oauth.Token, error) {
	var row oauthTokenRow
	err := conn(ctx, r.DB).Where("hash = ?", h[:]).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return oauth.Token{}, fmt.Errorf("%w: oauth token", domain.ErrNotFound)
	}
	if err != nil {
		return oauth.Token{}, fmt.Errorf("find oauth token: %w", err)
	}
	hash, err := oauth.ParseSecretHash(row.Hash)
	if err != nil {
		return oauth.Token{}, fmt.Errorf("corrupt oauth token: %v", err)
	}
	kind, err := oauth.ParseTokenKind(row.Kind)
	if err != nil {
		return oauth.Token{}, fmt.Errorf("corrupt oauth token: %v", err)
	}
	return oauth.Token{
		Hash: hash, Kind: kind, Connection: oauth.ConnectionID(row.ConnectionID), ExpiresAt: row.ExpiresAt, UsedAt: timeOrZero(row.UsedAt),
	}, nil
}

func (r *OAuthRepository) MarkTokenUsed(ctx context.Context, t oauth.Token) error {
	if err := conn(ctx, r.DB).Model(&oauthTokenRow{}).Where("hash = ?", t.Hash[:]).
		Update("used_at", timePtr(t.UsedAt)).Error; err != nil {
		return fmt.Errorf("mark oauth token used: %w", err)
	}
	return nil
}

func (r *OAuthRepository) DeleteConnectionTokens(ctx context.Context, id oauth.ConnectionID) error {
	if err := conn(ctx, r.DB).Where("connection_id = ?", uuid.UUID(id)).Delete(&oauthTokenRow{}).Error; err != nil {
		return fmt.Errorf("delete oauth connection tokens: %w", err)
	}
	return nil
}

func (r *OAuthRepository) DeleteToken(ctx context.Context, h oauth.SecretHash) error {
	if err := conn(ctx, r.DB).Where("hash = ?", h[:]).Delete(&oauthTokenRow{}).Error; err != nil {
		return fmt.Errorf("delete oauth token: %w", err)
	}
	return nil
}

// PurgeStale は使えなくなった行を消す。期限切れの申請・認可コード・トークン(使用済みのリフレッシュトークンは、
// 再提示を漏れと見なして接続を切れるよう、used_at ではなく expires_at まで残す)、使えるトークンもコードも無く connectionsBefore より前に接続して(使って)からそのままの
// 接続、clientsBefore より前に登録して一度も接続されておらず、接続も申請も無いクライアント(一度でも接続した
// クライアントは、切断後の再接続で client_id が無効にならないよう消さない)。
// 申請・コード・トークンの行を消すときは接続の行を押さえない(消すのはどの操作でも成功しない行だけで、読んだ直後に
// 消えても不在として invalid_grant・401 になるだけ)。
// 接続は再承認(EnsureConnection)で使い直されるので、押さえてから消す(purgeDeadConnections)。
// クライアントは申請を消した後に、接続したことの印・接続・申請が無いことを同じ文で確かめて消す。承認は
// MarkClientConnected で同じ行を押さえるので、承認が先なら印が付いて消さず、削除が先なら承認が ErrNotFound になる。
func (r *OAuthRepository) PurgeStale(ctx context.Context, now, connectionsBefore, clientsBefore time.Time) error {
	db := conn(ctx, r.DB)
	if err := db.Where("expires_at < ?", now).Delete(&oauthRequestRow{}).Error; err != nil {
		return fmt.Errorf("purge oauth requests: %w", err)
	}
	if err := db.Where("expires_at < ?", now).Delete(&oauthCodeRow{}).Error; err != nil {
		return fmt.Errorf("purge oauth codes: %w", err)
	}
	if err := db.Where("expires_at < ?", now).Delete(&oauthTokenRow{}).Error; err != nil {
		return fmt.Errorf("purge oauth tokens: %w", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return purgeDeadConnections(tx, now, connectionsBefore) }); err != nil {
		return err
	}
	if err := db.Where("created_at < ? AND first_connected_at IS NULL", clientsBefore).
		Where("NOT EXISTS (SELECT 1 FROM oauth_connections c WHERE c.client_id = oauth_clients.id)").
		Where("NOT EXISTS (SELECT 1 FROM oauth_requests q WHERE q.client_id = oauth_clients.id)").
		Delete(&oauthClientRow{}).Error; err != nil {
		return fmt.Errorf("purge oauth clients: %w", err)
	}
	return nil
}

// deadConnection は、使えるトークン(期限内で未使用)もコード(期限内で未使用)も無く、@before より前に接続して、
// その後 @before までに使っていない接続の条件。どの操作でも使えず、再承認を待つだけの接続。
const deadConnection = `connected_at < @before AND (last_used_at IS NULL OR last_used_at < @before)
	AND NOT EXISTS (SELECT 1 FROM oauth_tokens t
		WHERE t.connection_id = oauth_connections.id AND t.expires_at > @now AND t.used_at IS NULL)
	AND NOT EXISTS (SELECT 1 FROM oauth_codes c
		WHERE c.connection_id = oauth_connections.id AND c.expires_at > @now AND c.used_at IS NULL)`

// purgeDeadConnections は使えなくなった接続を、そのコード・トークンとともに消す。トランザクションの中で呼ぶ。
// 再承認は EnsureConnection で接続の行を押さえてからコードを足すので、候補を FOR UPDATE SKIP LOCKED で押さえ
// (押さえられている行は次の掃除に回す)、押さえた後の新しい文で条件を確かめ直してから消す。1 文で消すと、
// ロックを待つ間にコミットされたコードを古いスナップショットのまま見落とし、再承認したばかりの接続を消しうる。
// SKIP LOCKED なので待たず、接続を ID 昇順に押さえる切断(DeleteUserConnections)ともデッドロックしない。
func purgeDeadConnections(tx *gorm.DB, now, before time.Time) error {
	args := map[string]any{"now": now, "before": before}
	var locked []uuid.UUID
	if err := tx.Model(&oauthConnectionRow{}).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where(deadConnection, args).Order("id").Pluck("id", &locked).Error; err != nil {
		return fmt.Errorf("lock dead oauth connections: %w", err)
	}
	if len(locked) == 0 {
		return nil
	}
	args["ids"] = locked
	var deleted []uuid.UUID
	if err := tx.Raw("DELETE FROM oauth_connections WHERE id IN @ids AND "+deadConnection+" RETURNING id", args).
		Scan(&deleted).Error; err != nil {
		return fmt.Errorf("purge dead oauth connections: %w", err)
	}
	if len(deleted) == 0 {
		return nil
	}
	return deleteChildren(tx, deleted)
}
