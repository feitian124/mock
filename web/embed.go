// Package web embeds the static single-page frontend into the binary.
package web

import _ "embed"

//go:embed index.html
var IndexHTML []byte

//go:embed app.js
var AppJS []byte

//go:embed style.css
var StyleCSS []byte
