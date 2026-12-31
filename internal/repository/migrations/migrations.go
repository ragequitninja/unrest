// Package migrations embeds backup's goose migrations.
package migrations

import "embed"

// FS holds the migrations, SQL only.
//
//go:embed *.sql
var FS embed.FS
