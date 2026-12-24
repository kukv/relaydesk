package db

// Conn は外部テストパッケージ(db_test)から conn を使うための公開口。
var Conn = conn

// Migrate は起動時の移行(表の掃除・AutoMigrate・データ移行)をテストから流すための公開口。
var Migrate = migrate

// RunDataMigrations と UpgradeStatusCategories は、起動時の移行をテストから直接流すための公開口。
var (
	RunDataMigrations       = runDataMigrations
	UpgradeStatusCategories = upgradeStatusCategories
)

// TableGrant と ApplyGrants は、付与の一覧とロールを差し替えて付与を流すための公開口。
type TableGrant = tableGrant

var ApplyGrants = applyGrants

// NewLogger は GORM ロガーを、DB に繋がずにテストから作るための公開口。
var NewLogger = newLogger
