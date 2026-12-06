package web

import (
	"embed"
	"io/fs"
	"strconv"
	"time"
)

// assetVersion busts browser caches per binary: the assets are embedded, so a
// restart is exactly when they change.
var assetVersion = strconv.FormatInt(time.Now().Unix(), 36)

//go:embed static
var staticEmbed embed.FS

// StaticFS serves the bundled HTMX, CSS and (later) stage scripts.
func StaticFS() fs.FS {
	sub, err := fs.Sub(staticEmbed, "static")
	if err != nil {
		panic(err)
	}
	return sub
}
