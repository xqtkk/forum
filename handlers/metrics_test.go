package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetrics(t *testing.T) {
	testDB(t)
	addUser(t, "m@example.test", "metric_user", "user")
	h := Metrics(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			http.Error(w, "x", 500)
			return
		}
		w.Write([]byte("ok"))
	}))
	for _, p := range []string{"/", "/post?id=1", "/broken", "/random/thing", "/random/other"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", p, nil))
	}
	get := func(auth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/metrics", nil)
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		MetricsHandler(w, r)
		return w
	}
	t.Setenv("METRICS_TOKEN", "")
	if w := get("anything"); w.Code != 404 {
		t.Fatalf("metrics without a token configured: %d", w.Code)
	}
	t.Setenv("METRICS_TOKEN", "s3cret")
	if w := get("wrong"); w.Code != 401 {
		t.Fatalf("wrong token: %d", w.Code)
	}
	body := get("s3cret").Body.String()
	for _, want := range []string{
		`forum_http_requests_total{route="home",method="GET",code="2xx"}`,
		`forum_http_requests_total{route="other",method="GET",code="5xx"} 1`,
		`forum_http_requests_total{route="other",method="GET",code="2xx"} 2`,
		`forum_http_request_duration_seconds_bucket{route="post",le="+Inf"}`,
		"# TYPE forum_http_request_duration_seconds histogram",
		"forum_users 1", "forum_posts 0", "forum_database_bytes",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in\n%s", want, body)
		}
	}
	if strings.Contains(body, "metric_user") || strings.Contains(body, "m@example.test") {
		t.Fatal("metrics name a member")
	}
}
