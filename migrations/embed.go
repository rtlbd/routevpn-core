// Package migrations embeds the versioned SQL migrations so that the migrate
// binary and the readiness schema check use exactly the files shipped with the
// build. Migration policy: docs/database/migration-policy.md.
package migrations

import "embed"

// FS contains every *.sql migration file at its root.
//
//go:embed *.sql
var FS embed.FS
