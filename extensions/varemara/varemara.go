// Package varemara is the Varemara language pack (SPEC §8.1, §10.15): Varemara source files (.vare) and module files (vare.mod).
// Varemara is a programming language in the spirit of Go; it has no language server yet, so the pack is its
// grammars and language configurations, which were written for Emetos and are in assets/ (no third-party material).
package varemara

import (
	"embed"

	"github.com/rm4n0s/emetos/extension"
	"github.com/rm4n0s/emetos/extensions/internal/langpack"
)

// ID is the id of the extension.
const ID = "emetos.varemara"

//go:embed all:assets
var assets embed.FS

// New is the Factory of the pack.
func New() extension.Extension {
	return langpack.New(langpack.Spec{
		ID: ID, Name: "Varemara Language Basics", Description: "Syntax highlighting and language configuration for Varemara source and module files (.vare, vare.mod).",
		Assets: assets,
	})
}
