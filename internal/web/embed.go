package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var staticEmbed embed.FS

// StaticFS serves the reusable CSS, fonts and logo the Svelte app links.
func StaticFS() fs.FS {
	sub, err := fs.Sub(staticEmbed, "static")
	if err != nil {
		panic(err)
	}
	return sub
}
