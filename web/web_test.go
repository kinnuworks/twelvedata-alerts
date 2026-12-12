package web_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"tripwire/web"
)

func serve(router *gin.Engine, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

var asset = regexp.MustCompile(`(?:href|src)="(/ui/[^"#?]+)"`)

// The UI loads at / and every asset its page links to is served from the binary.
func TestUIAndItsAssetsAreServed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	web.Register(router)

	page := serve(router, "/")
	if page.Code != http.StatusOK || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET /: %d %s", page.Code, page.Header().Get("Content-Type"))
	}
	links := asset.FindAllStringSubmatch(page.Body.String(), -1)
	if len(links) == 0 {
		t.Fatal("the page links no assets under /ui/")
	}
	for _, l := range links {
		if rec := serve(router, l[1]); rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("GET %s: %d, %d bytes", l[1], rec.Code, rec.Body.Len())
		}
	}
	if rec := serve(router, "/ui/no-such-file.js"); rec.Code != http.StatusNotFound {
		t.Fatalf("a missing asset: %d, want 404", rec.Code)
	}
}
