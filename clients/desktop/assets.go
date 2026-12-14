// Package desktop embeds the built frontend bundle so the jbox-desktop
// binary ships a self-contained UI. The frontend build (Vite/webpack) must
// output into clients/desktop/dist; the .keep placeholder keeps the empty
// directory embeddable before the first build.
package desktop

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed all:dist
var distDir embed.FS

// DistFS returns the frontend bundle rooted at its content root (the files
// inside clients/desktop/dist, without the "dist" prefix), suitable for
// http.FileServerFS and SPA fallback handling.
func DistFS() fs.FS {
	sub, err := fs.Sub(distDir, "dist")
	if err != nil {
		// fs.Sub can only fail for a missing root, which the embed
		// directive guarantees exists (all:dist includes .keep).
		panic(fmt.Sprintf("desktop: embed dist: %v", err))
	}
	return sub
}
