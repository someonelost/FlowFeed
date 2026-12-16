package web

import (
	"embed"
	"io/fs"
)

// The production bundle is built from frontend/ with its pinned lockfile.
// Include underscore-prefixed chunks emitted by the Vue compiler.
//
//go:embed all:dist dist/build-manifest.json
var assets embed.FS

var Files = assetRoot()

func assetRoot() fs.FS {
	root, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	return root
}
