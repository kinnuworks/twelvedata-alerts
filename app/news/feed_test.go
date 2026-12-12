package news

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"tripwire/platform/twelvedata"
)

// Headlines arrive HTML-escaped ("Faruqi &amp; Faruqi"); alerts carry them as people read them.
func TestPressReleasesUnescapeHeadlines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"press_releases":[{"id":"20261211X1","title":"Faruqi &amp; Faruqi urges NVDA investors &#8212; deadline","datetime":"2026-12-11 15:07:00"}]}`)
	}))
	defer srv.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	items, err := PressReleases{Client: twelvedata.NewClient(srv.URL, "test", twelvedata.NewLimiter(610), log)}.Latest(context.Background(), "NVDA")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Title != "Faruqi & Faruqi urges NVDA investors — deadline" {
		t.Fatalf("got %+v", items)
	}
}
