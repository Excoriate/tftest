// Package skills embeds the user-facing files from the same directory agents read.
package skills

import "embed"

// TFTest includes only the instructions and their local links, not authoring or evaluation files.
//
//go:embed tftest/SKILL.md tftest/references/reports.md
//go:embed tftest/examples/limits/README.md tftest/examples/limits/clean.md
var TFTest embed.FS
