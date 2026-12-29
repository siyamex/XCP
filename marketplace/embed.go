// Package marketplace holds the plugins that come with the panel (ADR-0246): the source of each is a folder of plugins/,
// reviewed as a pull request like any other change. See docs/guides/plugins.md.
package marketplace

import "embed"

// Plugins has one folder per plugin, named by its id.
//
//go:embed plugins
var Plugins embed.FS
