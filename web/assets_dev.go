//go:build !reviewhatch_bundle

package web

import "io/fs"

func Assets() fs.FS {
	return nil
}
