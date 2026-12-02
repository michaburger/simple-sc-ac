// Package schemas holds the message definitions of the mioty interfaces, built into the
// programs, and the JSON Schema files of the JSON formats (End-Point Passport). See
// README.md in this folder for the format.
package schemas

import "embed"

// FS contains the schema files.
//
//go:embed *.yaml *.schema.json
var FS embed.FS
