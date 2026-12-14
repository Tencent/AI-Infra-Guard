package utils

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tencent/AI-Infra-Guard/pkg/httpx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveIconURL(t *testing.T) {
	cases := []struct{ base, href, want string }{
		{"http://h:8080", "/favicon.ico", "http://h:8080/favicon.ico"},
		{"http://h:8080", "/i.png?v=2", "http://h:8080/i.png?v=2"},
		{"http://h:8080", "https://cdn.example.com/i.ico", "https://cdn.example.com/i.ico"},
		{"http://h:8080", "//cdn.example.com/i.ico", "http://cdn.example.com/i.ico"},
		{"http://h:8080/app/", "i.ico", "http://h:8080/app/i.ico"},
	}
	for _, c := range cases {
		got, err := resolveIconURL(c.base, c.href)
		if err != nil || got != c.want {
			t.Errorf("resolveIconURL(%q,%q)=%q,%v want %q", c.base, c.href, got, err, c.want)
		}
	}
}

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))))
	return buf.Bytes()
}

func newFaviconTestClient(t *testing.T, followRedirects bool) *httpx.HTTPX {
	t.Helper()
	hp, err := httpx.NewHttpx(&httpx.HTTPOptions{
		Timeout:         2 * time.Second,
		FollowRedirects: followRedirects,
	})
	require.NoError(t, err)
	return hp
}

func TestGetFaviconBytes_FallbackAndStatusValidation(t *testing.T) {
	iconBytes := testPNGBytes(t)

	t.Run("primary 200 returns primary without calling fallback", func(t *testing.T) {
		var fallbackCalls atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("/primary.png", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(iconBytes)
		})
		mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
			fallbackCalls.Add(1)
			_, _ = w.Write([]byte("fallback"))
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()

		got, err := GetFaviconBytes(newFaviconTestClient(t, true), srv.URL, []byte(`<link rel="icon" href="/primary.png">`))
		require.NoError(t, err)
		assert.Equal(t, iconBytes, got)
		assert.Equal(t, int32(0), fallbackCalls.Load())
	})

	for _, tc := range []struct {
		name   string
		status int
		body   []byte
	}{
		{name: "404 error body", status: http.StatusNotFound, body: []byte("<html>404 Not Found</html>")},
		{name: "500 error body", status: http.StatusInternalServerError, body: []byte("internal error")},
		{name: "204 no content", status: http.StatusNoContent, body: nil},
		{name: "200 empty body", status: http.StatusOK, body: nil},
	} {
		t.Run("primary "+tc.name+" falls back to favicon.ico", func(t *testing.T) {
			var fallbackCalls atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("/primary.png", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				if len(tc.body) > 0 {
					_, _ = w.Write(tc.body)
				}
			})
			mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
				fallbackCalls.Add(1)
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(iconBytes)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			got, err := GetFaviconBytes(newFaviconTestClient(t, true), srv.URL, []byte(`<link rel="icon" href="/primary.png">`))
			require.NoError(t, err)
			assert.Equal(t, iconBytes, got)
			assert.Equal(t, int32(1), fallbackCalls.Load())
		})
	}

	t.Run("all candidates failing returns nil", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/primary.png", func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("server error"))
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()

		got, err := GetFaviconBytes(newFaviconTestClient(t, true), srv.URL, []byte(`<link rel="icon" href="/primary.png">`))
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("redirect behavior follows client configuration", func(t *testing.T) {
		var fallbackCalls atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("/primary.png", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/cdn/icon.png", http.StatusFound)
		})
		mux.HandleFunc("/cdn/icon.png", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(iconBytes)
		})
		mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
			fallbackCalls.Add(1)
			_, _ = w.Write([]byte("fallback-icon"))
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()

		gotFollow, err := GetFaviconBytes(newFaviconTestClient(t, true), srv.URL, []byte(`<link rel="icon" href="/primary.png">`))
		require.NoError(t, err)
		assert.Equal(t, iconBytes, gotFollow)
		assert.Equal(t, int32(0), fallbackCalls.Load())

		gotNoFollow, err := GetFaviconBytes(newFaviconTestClient(t, false), srv.URL, []byte(`<link rel="icon" href="/primary.png">`))
		require.NoError(t, err)
		assert.Equal(t, []byte("fallback-icon"), gotNoFollow)
		assert.Equal(t, int32(1), fallbackCalls.Load())
	})

	t.Run("followed redirect to 404 falls back to favicon.ico", func(t *testing.T) {
		var fallbackCalls atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("/primary.png", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/missing.png", http.StatusFound)
		})
		mux.HandleFunc("/missing.png", func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
			fallbackCalls.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(iconBytes)
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()

		got, err := GetFaviconBytes(newFaviconTestClient(t, true), srv.URL, []byte(`<link rel="icon" href="/primary.png">`))
		require.NoError(t, err)
		assert.Equal(t, iconBytes, got)
		assert.Equal(t, int32(1), fallbackCalls.Load())
	})

	t.Run("multiple link tags skip failing candidate and stop at next valid icon", func(t *testing.T) {
		var fallbackCalls atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("/broken.png", func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		mux.HandleFunc("/valid.png", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(iconBytes)
		})
		mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
			fallbackCalls.Add(1)
			_, _ = w.Write([]byte("fallback"))
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()

		htmlDoc := []byte(`<link rel="icon" href="/broken.png"><link rel="shortcut icon" href="/valid.png">`)
		got, err := GetFaviconBytes(newFaviconTestClient(t, true), srv.URL, htmlDoc)
		require.NoError(t, err)
		assert.Equal(t, iconBytes, got)
		assert.Equal(t, int32(0), fallbackCalls.Load())
	})
}
