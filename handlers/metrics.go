package handlers

import (
	"crypto/subtle"
	"database/sql"
	"fmt"
	"forum/database"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Metrics for Prometheus at /metrics, in its text format. They are off
// unless METRICS_TOKEN is set; Prometheus then sends that token as a
// bearer token (see deploy/monitoring). Nothing in them identifies a person.

var startedAt = time.Now()

// durationBuckets are the upper bounds (seconds) of the latency histogram.
var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

type requestKey struct{ route, method, code string }

type histogram struct {
	counts []uint64 // per bucket, not cumulative
	sum    float64
	n      uint64
}

var metrics = struct {
	sync.Mutex
	requests  map[requestKey]uint64
	durations map[string]*histogram
	inflight  int
}{requests: map[requestKey]uint64{}, durations: map[string]*histogram{}}

// metricRoutes are the paths counted under their own name; anything else
// is "other", so random URLs cannot grow the list without end.
var metricRoutes = map[string]bool{
	"post": true, "comment": true, "login": true, "register": true, "logout": true, "create-post": true, "edit-post": true,
	"profile": true, "settings": true, "account": true, "messages": true, "notifications": true, "search": true, "static": true,
	"uploads": true, "api": true, "stickers": true, "moderation": true, "reports": true, "users": true, "stats": true,
	"lang": true, "bookmarks": true, "healthz": true, "feed.xml": true, "rss": true, "sitemap.xml": true, "robots.txt": true,
	"preview": true, "follow": true, "block": true, "google": true, "github": true, "discord": true,
}

func metricRoute(path string) string {
	if path == "/" {
		return "home"
	}
	first := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)[0]
	if metricRoutes[first] {
		return first
	}
	return "other"
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Metrics counts requests and how long they take. Long-lived event
// streams are counted but left out of the latency histogram.
func Metrics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		metrics.Lock()
		metrics.inflight++
		metrics.Unlock()
		defer func() {
			elapsed := time.Since(start).Seconds()
			route := metricRoute(r.URL.Path)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			method := r.Method
			switch method {
			case http.MethodGet, http.MethodHead, http.MethodPost:
			default:
				method = "other"
			}
			metrics.Lock()
			defer metrics.Unlock()
			metrics.inflight--
			metrics.requests[requestKey{route, method, fmt.Sprintf("%dxx", status/100)}]++
			if strings.HasSuffix(r.URL.Path, "/stream") {
				return
			}
			h := metrics.durations[route]
			if h == nil {
				h = &histogram{counts: make([]uint64, len(durationBuckets))}
				metrics.durations[route] = h
			}
			for i, le := range durationBuckets {
				if elapsed <= le {
					h.counts[i]++
					break
				}
			}
			h.sum += elapsed
			h.n++
		}()
		next.ServeHTTP(rec, r)
	})
}

// MetricsHandler writes the metrics for Prometheus.
func MetricsHandler(w http.ResponseWriter, r *http.Request) {
	token := os.Getenv("METRICS_TOKEN")
	if token == "" {
		http.NotFound(w, r)
		return
	}
	given, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	defer release()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	writeMetrics(w, db)
}

func writeMetrics(w http.ResponseWriter, db *sql.DB) {
	var b strings.Builder
	help := func(name, kind, text string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, text, name, kind)
	}
	metrics.Lock()
	help("forum_http_requests_total", "counter", "HTTP requests by route, method and status class.")
	keys := make([]requestKey, 0, len(metrics.requests))
	for k := range metrics.requests {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].route+keys[i].method+keys[i].code < keys[j].route+keys[j].method+keys[j].code
	})
	for _, k := range keys {
		fmt.Fprintf(&b, "forum_http_requests_total{route=%q,method=%q,code=%q} %d\n", k.route, k.method, k.code, metrics.requests[k])
	}
	help("forum_http_request_duration_seconds", "histogram", "Time to answer a request, by route.")
	routes := make([]string, 0, len(metrics.durations))
	for r := range metrics.durations {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	for _, route := range routes {
		h := metrics.durations[route]
		var cumulative uint64
		for i, le := range durationBuckets {
			cumulative += h.counts[i]
			fmt.Fprintf(&b, "forum_http_request_duration_seconds_bucket{route=%q,le=\"%g\"} %d\n", route, le, cumulative)
		}
		fmt.Fprintf(&b, "forum_http_request_duration_seconds_bucket{route=%q,le=\"+Inf\"} %d\n", route, h.n)
		fmt.Fprintf(&b, "forum_http_request_duration_seconds_sum{route=%q} %g\n", route, h.sum)
		fmt.Fprintf(&b, "forum_http_request_duration_seconds_count{route=%q} %d\n", route, h.n)
	}
	help("forum_http_requests_in_flight", "gauge", "Requests being answered right now.")
	fmt.Fprintf(&b, "forum_http_requests_in_flight %d\n", metrics.inflight)
	metrics.Unlock()

	help("forum_start_time_seconds", "gauge", "When the server started (Unix time).")
	fmt.Fprintf(&b, "forum_start_time_seconds %d\n", startedAt.Unix())
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	help("forum_go_goroutines", "gauge", "Goroutines.")
	fmt.Fprintf(&b, "forum_go_goroutines %d\n", runtime.NumGoroutine())
	help("forum_go_memory_bytes", "gauge", "Memory held by the Go runtime.")
	fmt.Fprintf(&b, "forum_go_memory_bytes %d\n", mem.Sys)
	help("forum_go_heap_bytes", "gauge", "Live heap memory.")
	fmt.Fprintf(&b, "forum_go_heap_bytes %d\n", mem.HeapAlloc)
	if info, err := os.Stat(database.DatabasePath()); err == nil {
		help("forum_database_bytes", "gauge", "Size of the SQLite database file.")
		fmt.Fprintf(&b, "forum_database_bytes %d\n", info.Size())
	}
	counts := []struct{ name, text, query string }{
		{"forum_users", "Members (not deleted).", "SELECT COUNT(*) FROM users WHERE deleted_at IS NULL"},
		{"forum_posts", "Published posts.", "SELECT COUNT(*) FROM posts WHERE status='published'"},
		{"forum_posts_pending", "Posts waiting for a moderator.", "SELECT COUNT(*) FROM posts WHERE status='pending'"},
		{"forum_comments", "Comments.", "SELECT COUNT(*) FROM comments"},
		{"forum_messages", "Private messages.", "SELECT COUNT(*) FROM messages"},
		{"forum_sessions", "Signed-in sessions.", "SELECT COUNT(*) FROM sessions WHERE expires_at>CURRENT_TIMESTAMP"},
		{"forum_active_users_15m", "Members active in the last 15 minutes.", "SELECT COUNT(DISTINCT user_id) FROM sessions WHERE last_seen>datetime('now','-15 minutes')"},
		{"forum_reports_open", "Reports nobody has handled.", "SELECT COUNT(*) FROM reports WHERE status='open'"},
		{"forum_locked_accounts", "Accounts locked after wrong passwords.", "SELECT COUNT(*) FROM login_attempts WHERE blocked_until>CURRENT_TIMESTAMP"},
	}
	for _, c := range counts {
		var n int64
		if err := db.QueryRow(c.query).Scan(&n); err != nil {
			continue
		}
		help(c.name, "gauge", c.text)
		fmt.Fprintf(&b, "%s %d\n", c.name, n)
	}
	_, _ = w.Write([]byte(b.String()))
}
