package server

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/archive"
	"github.com/reusing-code/postfach/backend/internal/auth"
	"github.com/reusing-code/postfach/backend/internal/backup"
	"github.com/reusing-code/postfach/backend/internal/blobstore"
	"github.com/reusing-code/postfach/backend/internal/config"
	"github.com/reusing-code/postfach/backend/internal/export"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/imapx"
	"github.com/reusing-code/postfach/backend/internal/llm"
	"github.com/reusing-code/postfach/backend/internal/messages"
	"github.com/reusing-code/postfach/backend/internal/middleware"
	"github.com/reusing-code/postfach/backend/internal/triage"
	"github.com/reusing-code/postfach/backend/internal/version"
)

type Server struct {
	cfg    config.Config
	logger *slog.Logger
	db     *sql.DB
	dialer imapx.Dialer
	llm    llm.Extractor
}

type Option func(*Server)

// WithIMAPDialer replaces the IMAP dialer (tests: the fake server's root CA).
func WithIMAPDialer(d imapx.Dialer) Option { return func(s *Server) { s.dialer = d } }

// WithLLM replaces the LLM client built from the config (tests).
func WithLLM(ex llm.Extractor) Option { return func(s *Server) { s.llm = ex } }

// New builds the server on an open database; the caller closes it after Run
// returns.
func New(cfg config.Config, logger *slog.Logger, sqlDB *sql.DB, opts ...Option) *Server {
	s := &Server{cfg: cfg, logger: logger, db: sqlDB, llm: llm.New(llm.Config{
		BaseURL: cfg.LLMBaseURL, Model: cfg.LLMModel, APIKey: cfg.LLMAPIKey, Timeout: cfg.LLMTimeout,
	})}
	for _, o := range opts {
		o(s)
	}
	return s
}

// app is the fully wired server: the handler plus the pieces tests need.
type app struct {
	handler  http.Handler
	patterns []string
	// start launches the background services on background; they end with ctx.
	start func(ctx context.Context)
	// background counts every goroutine that may still write to the data dir.
	background *sync.WaitGroup
}

// staleStagingAge is how old a staging file must be before startup removes
// it; younger ones may belong to an import running next to the server.
const staleStagingAge = 24 * time.Hour

// services is everything the routes and the background start need.
type services struct {
	registry *prometheus.Registry
	blobs    *blobstore.Store
	archive  *archive.Store
	accounts *accounts.Store
	runs     *backup.RunStore
	manager  *backup.Manager
	triage   *triage.Service
}

func (s *Server) buildApp() (*app, error) {
	svc, err := s.buildServices()
	if err != nil {
		return nil, err
	}
	if s.llm.Enabled() {
		s.logger.Info("llm enabled")
	} else {
		s.logger.Info("llm disabled")
	}
	handler, patterns := s.buildRoutes(svc)
	background := &sync.WaitGroup{}
	start := func(ctx context.Context) {
		svc.manager.Bind(ctx, background)
		svc.triage.Bind(ctx, background)
		if s.cfg.BackupInterval > 0 {
			backup.NewScheduler(svc.manager, s.userIDs, s.cfg.BackupInterval, s.logger).Start(ctx, background)
			s.logger.Info("scheduled backups enabled", "interval", s.cfg.BackupInterval.String())
		}
	}
	return &app{handler: handler, patterns: patterns, start: start, background: background}, nil
}

func (s *Server) userIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM users ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Server) buildServices() (*services, error) {
	blobs, err := blobstore.New(s.cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if n, err := blobs.CleanStale(staleStagingAge); err != nil {
		s.logger.Warn("cleaning staging files failed", "error", err)
	} else if n > 0 {
		s.logger.Info("removed stale staging files", "count", n)
	}
	arch := archive.NewStore(s.db, blobs)
	svc := &services{
		registry: prometheus.NewRegistry(),
		blobs:    blobs,
		archive:  arch,
		accounts: accounts.NewStore(s.db, s.cfg.EncryptionKeyBytes, arch),
		runs:     backup.NewRunStore(s.db),
	}
	// Runs left "running" belong to a previous process.
	n, err := svc.runs.MarkInterrupted(context.Background())
	if err != nil {
		return nil, err
	}
	if n > 0 {
		s.logger.Info("marked interrupted backup runs", "count", n)
	}
	triageRuns := triage.NewRunStore(s.db)
	n, err = triageRuns.MarkInterrupted(context.Background())
	if err != nil {
		return nil, err
	}
	if n > 0 {
		s.logger.Info("marked interrupted triage runs", "count", n)
	}
	svc.triage = &triage.Service{
		Accounts: svc.accounts, Dialer: s.dialer, LLM: s.llm, Guard: triageRuns, Runs: triageRuns,
		Rules: triage.NewRuleStore(s.db), Metrics: triage.NewMetrics(svc.registry), Logger: s.logger,
		Blobs: blobs, MaxMessageSize: s.cfg.MaxMessageSize,
	}
	engine := backup.NewEngine(backup.EngineConfig{
		DB: s.db, Dialer: s.dialer, Accounts: svc.accounts, Blobs: blobs, Runs: svc.runs,
		MaxSize: s.cfg.MaxMessageSize, Logger: s.logger, Metrics: backup.NewMetrics(svc.registry),
	})
	svc.manager = backup.NewManager(engine, svc.accounts, svc.runs, s.logger)
	svc.triage.Reserve = svc.manager.Reserve
	svc.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "postfach_archive_messages",
			Help: "Number of stored messages (all users).",
		}, func() float64 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			n, err := arch.Count(ctx)
			if err != nil {
				s.logger.Warn("counting messages for metrics failed", "error", err)
				return 0
			}
			return float64(n)
		}),
	)
	return svc, nil
}

// buildRoutes builds the public routes, the protected API (JWT) and the
// middleware chain. It returns the handler and the protected API patterns.
func (s *Server) buildRoutes(svc *services) (http.Handler, []string) {
	jwtSecret := []byte(s.cfg.JWTSecret)
	authStore := auth.NewStore(s.db)
	authHandler := auth.NewHandler(authStore, s.logger, jwtSecret, s.cfg.Registration)

	apiMux := newAPIMux()
	apiMux.HandleFunc("GET /api/v1/auth/me", authHandler.Me)
	apiMux.HandleFunc("PUT /api/v1/settings/password", authHandler.ChangePassword)
	apiMux.HandleFunc("GET /api/v1/capabilities", s.capabilities)

	accountsHandler := accounts.NewHandler(svc.accounts, s.dialer, s.logger)
	accountsHandler.SetBackupInfo(backup.NewDecorator(svc.manager, svc.runs))
	backupHandler := backup.NewHandler(svc.manager, svc.runs, svc.accounts, s.logger)
	apiMux.HandleFunc("POST /api/v1/backup", backupHandler.StartAll)
	apiMux.HandleFunc("POST /api/v1/accounts/{id}/backup", backupHandler.Start)
	apiMux.HandleFunc("GET /api/v1/accounts/{id}/runs", backupHandler.List)
	apiMux.HandleFunc("GET /api/v1/runs/{runId}", backupHandler.Get)

	triageHandler := triage.NewHandler(svc.triage, s.logger)
	apiMux.HandleFunc("POST /api/v1/accounts/{id}/triage", triageHandler.Propose)
	apiMux.HandleFunc("POST /api/v1/accounts/{id}/triage/apply", triageHandler.Apply)
	apiMux.HandleFunc("GET /api/v1/accounts/{id}/triage/runs", triageHandler.Runs)
	apiMux.HandleFunc("GET /api/v1/accounts/{id}/triage/rules", triageHandler.ListRules)
	apiMux.HandleFunc("POST /api/v1/accounts/{id}/triage/rules", triageHandler.CreateRule)
	apiMux.HandleFunc("PUT /api/v1/accounts/{id}/triage/rules/{ruleId}", triageHandler.UpdateRule)
	apiMux.HandleFunc("DELETE /api/v1/accounts/{id}/triage/rules/{ruleId}", triageHandler.DeleteRule)

	messagesHandler := messages.NewHandler(svc.archive, svc.blobs, s.logger)
	apiMux.HandleFunc("GET /api/v1/messages", messagesHandler.Search)
	apiMux.HandleFunc("GET /api/v1/archive/folders", messagesHandler.Folders)
	apiMux.HandleFunc("GET /api/v1/messages/{id}", messagesHandler.Get)
	apiMux.HandleFunc("GET /api/v1/messages/{id}/attachments/{partId}", messagesHandler.Attachment)
	apiMux.HandleFunc("GET /api/v1/messages/{id}/raw", messagesHandler.Raw)
	apiMux.HandleFunc("GET /api/v1/accounts", accountsHandler.List)
	apiMux.HandleFunc("POST /api/v1/accounts", accountsHandler.Create)
	apiMux.HandleFunc("POST /api/v1/accounts/test", accountsHandler.TestConnection)
	apiMux.HandleFunc("POST /api/v1/accounts/folders", accountsHandler.Folders)
	apiMux.HandleFunc("GET /api/v1/accounts/{id}", accountsHandler.Get)
	apiMux.HandleFunc("PUT /api/v1/accounts/{id}", accountsHandler.Update)
	apiMux.HandleFunc("DELETE /api/v1/accounts/{id}", accountsHandler.Delete)

	exportHandler := export.NewHandler(s.db, svc.blobs, export.NewTickets(nil), s.logger)
	apiMux.HandleFunc("POST /api/v1/export/tickets", exportHandler.CreateTicket)

	protectedAPI := middleware.Auth(jwtSecret,
		middleware.WithTokenVersions(authStore),
		middleware.WithAuthLogger(s.logger),
	)(apiMux)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.Handle("GET /metrics", promhttp.HandlerFor(svc.registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /api/version", version.Handler)

	authRateLimit := middleware.RateLimitPerIP(s.cfg.AuthRateLimit, s.cfg.AuthRateWindow, s.cfg.TrustProxy)
	if s.cfg.AuthRateLimit <= 0 {
		s.logger.Info("auth rate limiting disabled", "reason", "AUTH_RATE_LIMIT is 0")
	}
	mux.Handle("POST /api/v1/auth/register", authRateLimit(http.HandlerFunc(authHandler.Register)))
	mux.Handle("POST /api/v1/auth/login", authRateLimit(http.HandlerFunc(authHandler.Login)))
	mux.HandleFunc("GET /api/v1/auth/config", authHandler.Config)
	// Public: the single-use ticket from POST /export/tickets is the
	// credential, so the browser can download without a bearer token.
	mux.HandleFunc("GET /api/v1/export/download", exportHandler.Download)
	mux.Handle("/api/v1/", protectedAPI)

	if s.cfg.StaticDir != "" {
		mux.Handle("/", spaHandler(s.cfg.StaticDir))
	}

	chain := middleware.Chain(mux,
		middleware.RequestID,
		middleware.Recovery(s.logger),
		middleware.NewHTTPMetrics(svc.registry).Metrics,
		middleware.Logging(s.logger),
		middleware.SecurityHeaders,
		middleware.CORS(s.cfg.CORSOrigin),
	)
	return chain, apiMux.patterns
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	httputil.WriteJSON(s.logger, w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if err := s.db.PingContext(r.Context()); err != nil {
		s.logger.Warn("readiness check failed", "check", "database")
		httputil.WriteJSON(s.logger, w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	if err := checkDataDir(s.cfg.DataDir); err != nil {
		s.logger.Warn("readiness check failed", "check", "data_dir")
		httputil.WriteJSON(s.logger, w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	httputil.WriteJSON(s.logger, w, http.StatusOK, map[string]string{"status": "ok"})
}

// checkDataDir makes sure the data dir exists and is writable by creating
// and removing a file in its tmp/ staging directory.
func checkDataDir(dir string) error {
	tmp := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(tmp, "readyz-*")
	if err != nil {
		return err
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}

// Shutdown budget: requests first, then the background work. Together they
// stay below Kubernetes' default grace period of 30s.
const (
	httpShutdownTimeout       = 10 * time.Second
	backgroundShutdownTimeout = 15 * time.Second
)

// Run serves until SIGINT/SIGTERM or a serve error. Either way it stops
// the background work and waits for it, so the caller can close the
// database afterwards.
func (s *Server) Run() error {
	a, err := s.buildApp()
	if err != nil {
		return err
	}
	srv := newHTTPServer(s.cfg.Port, a.handler)
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(quit)
	return s.serve(a, srv, quit)
}

func (s *Server) serve(a *app, srv *http.Server, quit <-chan os.Signal) error {
	bgCtx, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	a.start(bgCtx)

	errCh := make(chan error, 1)
	go func() {
		v := version.Get()
		s.logger.Info("server starting", "port", s.cfg.Port, "environment", s.cfg.Environment, "version", v.Version, "commit", v.Commit)
		errCh <- srv.ListenAndServe()
	}()

	var runErr error
	select {
	case err := <-errCh:
		runErr = err
	case sig := <-quit:
		s.logger.Info("shutting down", "signal", sig.String())
		ctx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
		runErr = srv.Shutdown(ctx)
		cancel()
	}

	stopBackground()
	if !waitTimeout(a.background, backgroundShutdownTimeout) {
		s.logger.Warn("background work still running at shutdown", "timeout", backgroundShutdownTimeout)
	}
	return runErr
}

// waitTimeout waits for wg and reports whether it finished in time.
func waitTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// No WriteTimeout: raw message and attachment downloads may be large.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 5 * time.Minute
	idleTimeout       = 2 * time.Minute
)

func newHTTPServer(port int, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
	}
}

// spaCSP is the policy of the SPA. img-src allows https: because the
// sandboxed srcdoc frame of a message inherits it and "Show remote content"
// must work there; the frame sets its own, stricter policy.
const spaCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https:; font-src 'self' data:; connect-src 'self'; frame-src 'self'; " +
	"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func spaHandler(dir string) http.Handler {
	fsys := os.DirFS(dir)
	fileServer := http.FileServer(http.FS(fsys))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", spaCSP)
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}

		if _, err := fs.Stat(fsys, path); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}

		// Fall back to index.html for SPA routing
		r.URL.Path = "/"
		fileServer.ServeHTTP(w, r)
	})
}
