package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"forum/database"
	"forum/handlers"
	"forum/ratelimit"
	"forum/serverconfig"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type clientLimit struct {
	limiter *ratelimit.Bucket
	seen    time.Time
}

var clientLimits = struct {
	sync.Mutex
	entries map[string]clientLimit
}{entries: make(map[string]clientLimit)}

func main() {
	if err := serverconfig.LoadEnvFile("forum.env"); err != nil {
		log.Fatalf("forum.env: %v", err)
	}
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

// healthcheck asks this machine's running server for /healthz and returns
// the exit code Docker's HEALTHCHECK expects: 0 healthy, 1 not.
func healthcheck() int {
	addr := os.Getenv("FORUM_ADDR")
	if addr == "" {
		addr = "127.0.0.1:4000"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 1
	}
	scheme := "https"
	if os.Getenv("FORUM_HTTP") == "1" {
		scheme = "http"
	}
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
		// Only ever talks to itself on the loopback address, where the
		// certificate may be self-signed.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
	}}
	response, err := client.Get(scheme + "://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return 1
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/static/", handlers.StaticCache(http.StripPrefix("/static/", http.FileServer(http.Dir("./static")))))
	mux.Handle("/uploads/", handlers.StaticCache(http.StripPrefix("/uploads/", http.FileServer(http.Dir("uploads")))))
	mux.HandleFunc("/robots.txt", handlers.RobotsHandler)
	mux.HandleFunc("/sitemap.xml", handlers.SitemapHandler)
	mux.HandleFunc("/.well-known/security.txt", handlers.SecurityTxtHandler)
	mux.HandleFunc("/healthz", handlers.HealthHandler)
	mux.HandleFunc("/metrics", handlers.MetricsHandler)
	mux.HandleFunc("/rss.xml", handlers.RSSHandler)
	// The app manifest and the service worker live at the site root, so the
	// service worker may handle every page of the forum.
	mux.HandleFunc("/manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join("static", "manifest.webmanifest"))
	})
	mux.HandleFunc("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join("static", "sw.js"))
	})
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/static/favicon.svg?v=12", http.StatusMovedPermanently)
	})
	routes := map[string]http.HandlerFunc{
		"/": handlers.HomeHandler, "/register": handlers.RegisterHandler, "/login": handlers.LoginHandler, "/logout": handlers.LogoutHandler,
		"/create-post": handlers.CreatePostHandler, "/edit-post": handlers.EditPostHandler, "/post": handlers.PostHandler, "/comment": handlers.CommentHandler,
		"/my-posts": handlers.UserPostHandler, "/liked-posts": handlers.LikePostHandler, "/bookmarks": handlers.BookmarksHandler, "/notifications": handlers.NotificationsHandler, "/notifications/read": handlers.ReadNotificationsHandler, "/notifications/count": handlers.NotificationCountHandler,
		"/activity-page": handlers.GetUserActivity, "/profile": handlers.ProfileHandler,
		"/gomoder": handlers.ShowPromotionFormHandler, "/submit-promotion-request": handlers.SubmitPromotionRequestHandler, "/approve-request": handlers.ApproveRequestHandler, "/deny-request": handlers.DenyRequestHandler, "/requests": handlers.AdminPromotionRequestsHandler,
		"/reports": handlers.ReportsHandler, "/moderation": handlers.ModerationHandler, "/categories": handlers.CategoryHandler, "/users": handlers.UserListHandler,
		"/google/login": handlers.GoogleLogin, "/google/callback": handlers.GoogleCallback, "/callback": handlers.GoogleCallback, "/github/login": handlers.GitHubLogin, "/github/callback": handlers.GitHubCallback, "/discord/login": handlers.DiscordLogin, "/discord/callback": handlers.DiscordCallback,
		"/account/connect": handlers.ConnectOAuthHandler, "/account/email": handlers.RequestVerificationHandler, "/forgot-password": handlers.ForgotPasswordHandler, "/reset-password": handlers.ResetPasswordHandler, "/verify-email": handlers.VerifyEmailHandler,
		"/settings": handlers.SettingsHandler, "/follow": handlers.FollowHandler, "/post-history": handlers.PostHistoryHandler, "/account/password": handlers.ChangePasswordHandler, "/account/change-email": handlers.ChangeEmailHandler, "/confirm-email": handlers.ConfirmEmailHandler, "/account/delete": handlers.DeleteAccountHandler,
		"/audit": handlers.AuditHandler, "/stats": handlers.StatsHandler, "/preview": handlers.PreviewHandler, "/notifications/stream": handlers.NotificationStreamHandler,
		"/messages": handlers.MessagesHandler, "/lang": handlers.LangHandler, "/block": handlers.BlockHandler, "/search": handlers.SearchHandler, "/account/notifications": handlers.NotificationSettingsHandler, "/account/export": handlers.ExportHandler, "/account/sessions": handlers.SessionsHandler, "/account/telegram": handlers.TelegramHandler, "/account/api-tokens": handlers.APITokensHandler, "/account/passkeys": handlers.PasskeysHandler, "/passkeys/register/begin": handlers.PasskeyRegisterBeginHandler, "/passkeys/register/finish": handlers.PasskeyRegisterFinishHandler, "/passkeys/login/begin": handlers.PasskeyLoginBeginHandler, "/passkeys/login/finish": handlers.PasskeyLoginFinishHandler, "/api/v1/": handlers.APIHandler, "/banned-words": handlers.BannedWordsHandler, "/stickers": handlers.StickersHandler, "/login/2fa": handlers.LoginTwoFactorHandler, "/account/2fa": handlers.TwoFactorHandler,
	}
	if handlers.DevMode() {
		handlers.DevRoutes(mux)
	}
	for path, handler := range routes {
		mux.Handle(path, RateLimitMiddleware(handler))
	}
	return mux
}
func run(ctx context.Context) error {
	addr := os.Getenv("FORUM_ADDR")
	if addr == "" {
		addr = "127.0.0.1:4000"
	}
	tlsConfig, err := serverconfig.Configure(addr)
	if err != nil {
		return err
	}
	db, err := database.InitDB()
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err = db.Exec("INSERT OR IGNORE INTO categories(name) VALUES('General'),('Technology')"); err != nil {
		return err
	}
	if handlers.DevMode() {
		created, err := database.EnsureDevAdmin(db, filepath.Join(".local", "dev-admin.txt"))
		if err != nil {
			return err
		}
		if created {
			log.Printf("Dev mode: created a local administrator, credentials in .local/dev-admin.txt")
		}
	}
	if err = serverconfig.DailyBackup(db); err != nil {
		return err
	}
	go func() {
		if err := serverconfig.OffsiteBackup(ctx); err != nil {
			log.Printf("off-site backup failed, retrying in an hour: %v", err)
		}
	}()
	app := &handlers.App{DB: db}
	server := &http.Server{Addr: addr, Handler: handlers.RequestLog(handlers.Metrics(handlers.Compress(handlers.DevInject(app.Handler(handlers.Localize(handlers.ProtectRequests(newMux()))))))), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second, TLSConfig: tlsConfig}
	errorsCh := make(chan error, 1)
	go func() {
		log.Printf("Forum listening on %s", os.Getenv("PUBLIC_BASE_URL"))
		if tlsConfig == nil {
			errorsCh <- server.ListenAndServe()
		} else {
			errorsCh <- server.ListenAndServeTLS("", "")
		}
	}()
	jobCtx, cancelJobs := context.WithCancel(ctx)
	// The jobs finish what they are doing before the database closes: a digest
	// that was mailed but not marked as sent would go out again.
	var jobs sync.WaitGroup
	for _, job := range []func(context.Context, *sql.DB){serverconfig.Maintain, handlers.RunBackground, handlers.RunTelegram} {
		jobs.Add(1)
		go func() { defer jobs.Done(); job(jobCtx, db) }()
	}
	defer func() { cancelJobs(); jobs.Wait() }()
	select {
	case err = <-errorsCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		cancelJobs()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		log.Print("Finishing active requests...")
		if err = server.Shutdown(shutdown); err != nil {
			server.Close()
			return err
		}
		return nil
	}
}
func RateLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path != "/google/login" && r.URL.Path != "/github/login" && r.URL.Path != "/discord/login" {
			next.ServeHTTP(w, r)
			return
		}
		host := handlers.ClientIP(r)
		now := time.Now()
		clientLimits.Lock()
		for key, value := range clientLimits.entries {
			if now.Sub(value.seen) > 10*time.Minute {
				delete(clientLimits.entries, key)
			}
		}
		entry, ok := clientLimits.entries[host]
		if !ok {
			if len(clientLimits.entries) >= 10000 {
				clientLimits.Unlock()
				w.Header().Set("Retry-After", "60")
				handlers.ErrorHandler(w, "Too many requests", 429)
				return
			}
			entry = clientLimit{limiter: ratelimit.NewBucket(500*time.Millisecond, 30)}
		}
		entry.seen = now
		clientLimits.entries[host] = entry
		allowed := entry.limiter.Allow()
		clientLimits.Unlock()
		if !allowed {
			w.Header().Set("Retry-After", "2")
			handlers.ErrorHandler(w, "Too many requests. Please wait a moment.", 429)
			return
		}
		next.ServeHTTP(w, r)
	})
}
