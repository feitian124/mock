// Package web embeds the static single-page frontend into the binary.
package web

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

//go:embed index.html
var IndexHTML []byte

//go:embed app.js
var AppJS []byte

//go:embed style.css
var StyleCSS []byte

// AppHash and StyleHash are short content hashes appended as ?v= cache busters.
var (
	AppHash   string
	StyleHash string
)

func init() {
	AppHash = shortHash(AppJS)
	StyleHash = shortHash(StyleCSS)
	IndexHTML = bytes.ReplaceAll(IndexHTML, []byte(`href="/style.css"`), []byte(`href="/style.css?v=`+StyleHash+`"`))
	IndexHTML = bytes.ReplaceAll(IndexHTML, []byte(`src="/app.js"`), []byte(`src="/app.js?v=`+AppHash+`"`))
}

func shortHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:4])
}
