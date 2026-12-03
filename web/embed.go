// Package web embeds the panel's interface.
package web

import "embed"

// App contains app/: the interface, a Next.js static export built from frontend/ by `make ui`
// (docs/adr/0009). "all:" keeps the _next/ folder, which a plain pattern would skip.
//
//go:embed all:app
var App embed.FS
