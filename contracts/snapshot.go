package contracts

import _ "embed"

// SnapshotSchema is the same v1 schema used by the offline contract checks.
//
//go:embed onepage.schema.json
var SnapshotSchema string
