package webserver

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aetaric/checkrr/check"
	"github.com/aetaric/checkrr/events"
	"github.com/aetaric/checkrr/logging"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/gin-gonic/gin"
	"github.com/knadh/koanf/v2"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/robfig/cron/v3"
)

//go:embed build
var staticFS embed.FS

type BaseURL string

func (b BaseURL) Normalize() BaseURL {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "/" {
		return "/"
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return BaseURL(s)
}

func (b BaseURL) String() string {
	return string(b)
}

type Deps struct {
	Store      *store.Store
	Checkrr    *check.Checkrr
	Progress   *progress.Tracker
	Bus        *events.Bus
	Logger     *logging.Log
	Localizer  *i18n.Localizer
	FullConfig *koanf.Koanf
	WebConfig  *koanf.Koanf
	Version    string
	StartedAt  time.Time
}

type Webserver struct {
	Port           int
	BaseURL        BaseURL
	tls            bool
	cert           string
	key            string
	trustedProxies []string
	auth           AuthConfig
	mcpEnabled     bool
	mcpAllowWrite  bool

	store      *store.Store
	checkrr    *check.Checkrr
	progress   *progress.Tracker
	bus        *events.Bus
	logger     *logging.Log
	localizer  *i18n.Localizer
	fullConfig *koanf.Koanf
	webConfig  *koanf.Koanf
	version    string
	startedAt  time.Time

	schedMu   sync.RWMutex
	scheduler *cron.Cron
	cronEntry cron.EntryID

	httpSrv *http.Server
}

func New(d Deps) *Webserver {
	started := d.StartedAt
	if started.IsZero() {
		started = time.Now().UTC()
	}
	ver := d.Version
	if ver == "" {
		ver = "development"
	}

	w := &Webserver{
		store:      d.Store,
		checkrr:    d.Checkrr,
		progress:   d.Progress,
		bus:        d.Bus,
		logger:     d.Logger,
		localizer:  d.Localizer,
		fullConfig: d.FullConfig,
		webConfig:  d.WebConfig,
		version:    ver,
		startedAt:  started,
		BaseURL:    "/",
		Port:       8585,
	}

	if d.WebConfig != nil {
		if d.WebConfig.Int("port") > 0 {
			w.Port = d.WebConfig.Int("port")
		}
		w.tls = d.WebConfig.Bool("tls")
		if w.tls {
			w.cert = d.WebConfig.String("certs.cert")
			w.key = d.WebConfig.String("certs.key")
		}
		w.BaseURL = BaseURL(d.WebConfig.String("baseurl")).Normalize()
		if tp := d.WebConfig.Strings("trustedproxies"); len(tp) > 0 {
			w.trustedProxies = tp
		}
		w.auth = parseAuthConfig(d.WebConfig)
		w.mcpEnabled = d.WebConfig.Bool("mcp.enabled")
		w.mcpAllowWrite = d.WebConfig.Bool("mcp.allowwrite")
	}
	return w
}

func (w *Webserver) SetScheduler(s *cron.Cron, entryID cron.EntryID) {
	w.schedMu.Lock()
	defer w.schedMu.Unlock()
	w.scheduler = s
	w.cronEntry = entryID
}

func (w *Webserver) nextRunAt() *time.Time {
	w.schedMu.RLock()
	defer w.schedMu.RUnlock()
	if w.scheduler == nil || w.cronEntry == 0 {
		return nil
	}
	next := w.scheduler.Entry(w.cronEntry).Next
	if next.IsZero() {
		return nil
	}
	u := next.UTC()
	return &u
}

func (w *Webserver) BuildRouter() *gin.Engine {
	if w.fullConfig != nil && w.fullConfig.Bool("checkrr.debug") {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}

	router := gin.New()
	router.Use(gin.Recovery())

	if len(w.trustedProxies) > 0 {
		if err := router.SetTrustedProxies(w.trustedProxies); err != nil && w.logger != nil {
			w.logger.Warn(fmt.Sprintf("Error setting trusted proxies: %v", err))
		}
	} else {
		_ = router.SetTrustedProxies(nil)
	}

	base := w.BaseURL.String()

	// Public health probe (no auth).
	router.GET(base+"api/v1/health", w.handleHealth)

	// Authenticated versioned API.
	apiV1 := router.Group(base + "api/v1")
	apiV1.Use(w.authMiddleware(false))
	w.registerV1Routes(apiV1)

	// Authenticated legacy routes (read-only preserved; destructive mutations return 410).
	apiLegacy := router.Group(base + "api")
	apiLegacy.Use(w.authMiddleware(false))
	w.registerLegacyRoutes(apiLegacy)

	// Prometheus metrics endpoint (protected when auth is configured).
	metricsGroup := router.Group(base)
	metricsGroup.Use(w.authMiddleware(false))
	metricsGroup.GET("metrics", w.handleMetrics)

	// Optional embedded MCP Streamable HTTP endpoint.
	if w.mcpEnabled {
		mcpPath := strings.TrimSuffix(base, "/") + "/mcp"
		if base == "/" {
			mcpPath = "/mcp"
		}
		mcpGroup := router.Group("/")
		mcpGroup.POST(mcpPath, w.authMiddleware(true), w.handleMCP)
	}

	// Serve embedded SPA.
	w.registerStaticSPA(router, base)

	return router
}

func (w *Webserver) Run() error {
	router := w.BuildRouter()
	addr := fmt.Sprintf(":%d", w.Port)
	w.httpSrv = &http.Server{
		Addr:    addr,
		Handler: router,
	}

	if w.tls {
		if w.logger != nil {
			w.logger.Infof("Starting HTTPS Webserver on port %d", w.Port)
		}
		err := w.httpSrv.ListenAndServeTLS(w.cert, w.key)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}

	if w.logger != nil {
		w.logger.Infof("Starting HTTP Webserver on port %d", w.Port)
	}
	err := w.httpSrv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (w *Webserver) Shutdown(ctx context.Context) error {
	if w.httpSrv == nil {
		return nil
	}
	return w.httpSrv.Shutdown(ctx)
}

func (w *Webserver) registerStaticSPA(router *gin.Engine, base string) {
	sub, err := fs.Sub(staticFS, "build")
	if err != nil {
		return
	}
	fileServer := http.FS(sub)
	indexBytes, _ := fs.ReadFile(sub, "index.html")

	apiPrefix := base + "api/"
	mcpPrefix := base + "mcp"
	metricsPath := base + "metrics"

	router.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if strings.HasPrefix(reqPath, apiPrefix) || reqPath == strings.TrimSuffix(apiPrefix, "/") ||
			reqPath == mcpPrefix || strings.HasPrefix(reqPath, mcpPrefix+"/") ||
			reqPath == metricsPath {
			writeErr(c, http.StatusNotFound, "not_found", "endpoint not found")
			return
		}
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			writeErr(c, http.StatusNotFound, "not_found", "not found")
			return
		}

		rel := reqPath
		if base != "/" {
			if !strings.HasPrefix(reqPath, base) {
				if reqPath == strings.TrimSuffix(base, "/") {
					c.Redirect(http.StatusTemporaryRedirect, base)
					return
				}
				writeErr(c, http.StatusNotFound, "not_found", "not found")
				return
			}
			rel = strings.TrimPrefix(reqPath, base)
		} else {
			rel = strings.TrimPrefix(reqPath, "/")
		}

		if rel != "" && !strings.HasSuffix(rel, "/") {
			if f, err := fileServer.Open(rel); err == nil {
				_ = f.Close()
				c.FileFromFS(rel, fileServer)
				return
			}
		}

		// SPA fallback
		if len(indexBytes) > 0 {
			c.Data(http.StatusOK, "text/html; charset=utf-8", indexBytes)
			return
		}
		writeErr(c, http.StatusNotFound, "not_found", "UI build assets not found")
	})
}

func writeErr(c *gin.Context, status int, code, msg string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    code,
			"message": msg,
		},
	})
}
