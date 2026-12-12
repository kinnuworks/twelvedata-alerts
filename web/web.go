// Package web serves the trader UI, embedded in the binary.
package web

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed static
var files embed.FS

// Register serves the UI at /.
func Register(r *gin.Engine) {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	r.GET("/", func(c *gin.Context) { c.FileFromFS("/", http.FS(sub)) })
	r.StaticFS("/ui", http.FS(sub))
}
