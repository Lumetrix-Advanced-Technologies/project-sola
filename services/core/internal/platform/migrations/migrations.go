// Package migrations embeds the platform schema migrations (schema
// "platform", contract §5). They always run before any module migration.
package migrations

import "embed"

// FS holds NNNN_name.sql files for the platform schema.
//
//go:embed *.sql
var FS embed.FS
