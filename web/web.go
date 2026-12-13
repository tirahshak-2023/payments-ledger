// Package web holds the payments page and its static assets.
package web

import "embed"

//go:embed index.html app.js style.css
var Files embed.FS
