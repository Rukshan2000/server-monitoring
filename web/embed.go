// Package web embeds the built dashboard. Run "npm run build" here before "go build".
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// UI is the built application; it has no index.html until the frontend is built.
func UI() fs.FS {
	sub, _ := fs.Sub(dist, "dist")
	return sub
}
