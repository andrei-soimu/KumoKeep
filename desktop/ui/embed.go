// Package ui embeds the desktop app's window: a Svelte app (this folder)
// that `make desktop-ui` builds into dist/.
package ui

import (
	"embed"
	"io/fs"
	"testing/fstest"
)

//go:embed all:dist
var dist embed.FS

const placeholder = `<!doctype html><meta charset="utf-8"><title>KumoKeep</title>
<p style="font-family:sans-serif">The window isn't built yet. Run <code>make desktop-ui</code>, then rebuild kumokeep-desktop.</p>`

// Assets returns the built UI, or a page saying it isn't built.
func Assets() fs.FS {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	if _, err := fs.Stat(files, "index.html"); err != nil {
		return fstest.MapFS{"index.html": {Data: []byte(placeholder)}}
	}
	return files
}
