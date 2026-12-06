// Package web holds the built admin UI. `make web` builds it into dist; a
// checkout without that step embeds only dist/.gitkeep and serves no UI.
package web

import "embed"

// Dist is the dist directory.
//
//go:embed all:dist
var Dist embed.FS
