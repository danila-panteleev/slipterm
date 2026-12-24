package store

import (
	"database/sql"

	_ "modernc.org/sqlite"
)

func openRawSQLite(path string) (*sql.DB, error) {
	return sql.Open("sqlite", path)
}
