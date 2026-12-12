package db

// Conn は外部テストパッケージ(db_test)から conn を使うための公開口。
var Conn = conn

// RunDataMigrations と UpgradeStatusCategories は、起動時の移行をテストから直接流すための公開口。
var (
	RunDataMigrations       = runDataMigrations
	UpgradeStatusCategories = upgradeStatusCategories
)
