//go:build reviewhatch_bundle

package web

import (
	"embed"
	"io/fs"
)

//go:embed dist/index.html dist/assets
var bundle embed.FS

func Assets() fs.FS {
	assets, _ := fs.Sub(bundle, "dist")
	return assets
}
