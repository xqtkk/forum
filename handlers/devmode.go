package handlers

// Development mode (FORUM_DEV=1): templates are read from disk on every
// request, and every HTML page gets a small script that reloads the browser
// when templates/static files change or the server restarts.

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var devStartID = fmt.Sprintf("%d", time.Now().UnixNano())

// DevMode reports whether live-reload development mode is enabled.
func DevMode() bool { return os.Getenv("FORUM_DEV") == "1" }

func templateFS() fs.FS {
	if DevMode() {
		return os.DirFS("templates")
	}
	return templatesEmbedded()
}

// devVersion changes whenever the server restarts or a watched file changes.
func devVersion() string {
	var latest int64
	var count int
	for _, dir := range []string{"templates", "static"} {
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, err := d.Info(); err == nil {
				count++
				if t := info.ModTime().UnixNano(); t > latest {
					latest = t
				}
			}
			return nil
		})
	}
	return fmt.Sprintf("%s-%d-%d", devStartID, latest, count)
}

const devLiveJS = `(function(){
  var current = null;
  function check(){
    fetch('/__dev/version', {cache: 'no-store'}).then(function(r){ return r.text(); }).then(function(v){
      if (current === null) { current = v; }
      else if (v !== current) { location.reload(); return; }
      setTimeout(check, 700);
    }).catch(function(){ setTimeout(check, 700); });
  }
  check();
})();`

// DevRoutes registers the live-reload endpoints.
func DevRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/__dev/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, devVersion())
	})
	mux.HandleFunc("/__dev/live.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		fmt.Fprint(w, devLiveJS)
	})
}

type devInjectWriter struct {
	http.ResponseWriter
	buf    bytes.Buffer
	status int
}

func (d *devInjectWriter) WriteHeader(code int) { d.status = code }
func (d *devInjectWriter) Write(b []byte) (int, error) {
	return d.buf.Write(b)
}

// DevInject adds the live-reload script to HTML responses in dev mode.
func DevInject(next http.Handler) http.Handler {
	if !DevMode() {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/__dev/") || strings.HasPrefix(r.URL.Path, "/static/") || strings.HasPrefix(r.URL.Path, "/uploads/") || r.URL.Path == "/notifications/stream" || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		dw := &devInjectWriter{ResponseWriter: w}
		next.ServeHTTP(dw, r)
		body := dw.buf.Bytes()
		if strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			tag := []byte(`<script src="/__dev/live.js"></script></body>`)
			if i := bytes.LastIndex(body, []byte("</body>")); i >= 0 {
				body = append(body[:i:i], append(tag, body[i+len("</body>"):]...)...)
			}
			w.Header().Del("Content-Length")
		}
		if dw.status != 0 {
			w.WriteHeader(dw.status)
		}
		_, _ = w.Write(body)
	})
}
