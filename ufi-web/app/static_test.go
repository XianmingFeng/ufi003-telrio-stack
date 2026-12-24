package main

import (
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func staticGet(path, accept, inm string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "http://127.0.0.1"+path, nil)
	r.RemoteAddr = "127.0.0.1:1234"
	if accept != "" {
		r.Header.Set("Accept-Encoding", accept)
	}
	if inm != "" {
		r.Header.Set("If-None-Match", inm)
	}
	w := httptest.NewRecorder()
	serve(w, r)
	return w
}

func TestStaticCaching(t *testing.T) {
	w := staticGet("/", "gzip", "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("ETag") == "" {
		t.Fatalf("index headers: code=%d %v", w.Code, w.Header())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr)
	if !strings.Contains(string(body), "/ui.js?v="+assetVersion) || !strings.Contains(string(body), "/ui.css?v="+assetVersion) {
		t.Fatal("index does not reference versioned assets")
	}
	w = staticGet("/ui.js?v="+assetVersion, "gzip", "")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("asset headers: code=%d %v", w.Code, w.Header())
	}
	etag := w.Header().Get("ETag")
	if w = staticGet("/ui.js?v="+assetVersion, "gzip", etag); w.Code != 304 {
		t.Fatalf("expected 304, got %d", w.Code)
	}
	w = staticGet("/ui.js", "", "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("Content-Encoding") != "" {
		t.Fatalf("unversioned asset headers: code=%d %v", w.Code, w.Header())
	}
	w = staticGet("/manifest.webmanifest", "", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/manifest+json" || strings.Contains(w.Body.String(), "icon-512") {
		t.Fatalf("manifest: code=%d %v", w.Code, w.Header())
	}
}
