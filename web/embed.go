package web

import "embed"

// Assets holds all embedded PWA static files.
//
//go:embed index.html app.js style.css desktop.css manifest.json sw.js icons fonts vendor
var Assets embed.FS
