// Package web embeds the built interface, so one image serves everything.
package web

import "embed"

//go:embed all:dist
var Dist embed.FS
