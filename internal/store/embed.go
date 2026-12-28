package store

import "embed"

//go:embed migrations/*.sql
var migrationsFS embed.FS

//go:embed migrations/postgres/*.sql
var pgMigrationsFS embed.FS
