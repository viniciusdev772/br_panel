// Package web embeds the HTML templates and static assets served by the panel.
package web

import "embed"

// FS contains templates/ and static/: the classic interface.
//
//go:embed templates static
var FS embed.FS

// App contains app/: the new interface, a Next.js static export built from frontend/ by `make ui`
// (docs/adr/0009). "all:" keeps the _next/ folder, which a plain pattern would skip.
//
//go:embed all:app
var App embed.FS
