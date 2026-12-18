package server

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"jbox/internal/apikey"
	"jbox/internal/assets"
	"jbox/internal/auth"
	"jbox/internal/collector"
	"jbox/internal/configapi"
	"jbox/internal/contentfilter"
	"jbox/internal/dnsdiag"
	"jbox/internal/kernel"
	"jbox/internal/mosdns"
	"jbox/internal/probe"
	"jbox/internal/proxy"
	"jbox/internal/secretseal"
	"jbox/internal/storage"
	"jbox/internal/wanexit"
)

// Dependencies holds all initialized backend services.
type Dependencies struct {
	RootDir  string
	Platform string
	Store    *storage.Store
	Auth     *auth.Manager
}

// Server wraps the panel HTTP handler together with the lifecycle context that
// every background goroutine (auto-update, traffic collection, probing, CPU
// sampling, ...) is bound to.
type Server struct {
	Handler http.Handler
	cancel  context.CancelFunc
	done    <-chan struct{}
	ctx     context.Context
}

// Done is closed once Shutdown has cancelled all background loops.
func (s *Server) Done() <-chan struct{} { return s.done }

// Context exposes the panel lifecycle context (cancelled by Shutdown).
func (s *Server) Context() context.Context { return s.ctx }

// ServeHTTP delegates to the wrapped handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Handler.ServeHTTP(w, r)
}

// Shutdown cancels all background goroutines started by New. ctx is honoured
// for future teardown steps that may need a deadline; cancellation itself is
// immediate.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.cancel != nil {
		s.cancel()
	}
	if s.done != nil {
		select {
		case <-s.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// New builds the main HTTP handler matching the Jbox panel API surface.
func New(deps Dependencies) *Server {
	cfgSvc := configapi.NewService(deps.Store)
	if deps.RootDir != "" {
		cfgSvc.Sealer = secretseal.NewSealer(filepath.Join(deps.RootDir, "secret.key"))
	}
	ctrlCfg := func() (string, string) {
		p := cfgSvc.GetProfile()
		return p.ControllerAddr, p.ControllerSec
	}
	kernelMgr := kernel.NewManager(deps.RootDir, deps.Platform, deps.Store, cfgSvc)
	_ = kernelMgr.EnsureConfig()
	ctrlProxy := proxy.NewController(cfgSvc)
	probeMgr := probe.NewManager(deps.Store, ctrlCfg)
	probeMgr.SetOnGroupsUpdated(kernelMgr.ReloadIfRunning)
	probeMgr.SetOnAutoRestart(func() { _ = kernelMgr.RestartCore() })
	ctrlProxy.OnDelayMeasured = probeMgr.RecordExternalDelays
	dnsMgr := dnsdiag.NewManager(deps.Store)
	mosdnsMgr := mosdns.NewManager(deps.RootDir, deps.Platform, deps.Store, func() int {
		return cfgSvc.GetProfile().MixedPort
	})
	_ = mosdnsMgr.EnsureSetup()
	dnsMgr.OnFlushCache = mosdnsMgr.FlushCache
	dnsMgr.LiveLogProvider = func(search, result string, limit int) ([]storage.DNSFilterRecord, int, int, int) {
		actionFilter := "all"
		if result == "block" {
			actionFilter = "blocked"
		}
		entries, sum, _, _ := mosdnsMgr.QueryLogs(search, actionFilter, "", limit)
		recs := make([]storage.DNSFilterRecord, 0, len(entries))
		for idx, e := range entries {
			res := "allow"
			if e.Blocked {
				res = "block"
			}
			recs = append(recs, storage.DNSFilterRecord{
				ID:        int64(idx + 1),
				Domain:    e.Domain,
				Result:    res,
				Target:    e.Client + " (" + e.Action + ")",
				Hits:      1,
				UpdatedAt: e.Time,
			})
		}
		return recs, sum.Total, sum.Blocked, sum.Total - sum.Blocked
	}
	cfSvc := contentfilter.NewService(deps.Store)
	wanMgr := wanexit.NewManager(deps.Store)
	apiKeyMgr, _ := apikey.NewManager(deps.Store)
	colSvc := collector.NewService(deps.RootDir, deps.Store)
	colSvc.ProfileProvider = cfgSvc.GetProfile
	cfgSvc.OnConfigChanged = kernelMgr.ReloadIfRunning
	cfgSvc.OnSubRefreshed = probeMgr.TriggerAIFilterAsync
	colSvc.OnBackupImported = kernelMgr.ReloadIfRunning

	bgCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		<-bgCtx.Done()
		close(done)
	}()
	go cfgSvc.StartAutoUpdateLoop(bgCtx)
	go probeMgr.StartFailoverLoop(bgCtx)
	go probeMgr.StartAIFilterLoop(bgCtx)
	go probeMgr.StartUnlockScheduler(bgCtx)
	go kernelMgr.StartWatchdog(bgCtx)
	go colSvc.StartTrafficLoop(bgCtx, ctrlCfg)
	go mosdnsMgr.StartMaintenanceLoop(bgCtx)
	go wanMgr.Start(bgCtx)
	colSvc.StartCPUSampler(bgCtx)
	colSvc.StartAutoUpdater(bgCtx)

	root := http.NewServeMux()

	// Public endpoints
	root.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	root.HandleFunc("GET /api/auth/status", deps.Auth.HandleStatus)
	root.HandleFunc("POST /api/auth/setup", deps.Auth.HandleSetup)
	root.HandleFunc("POST /api/auth/login", deps.Auth.HandleLogin)
	root.HandleFunc("POST /api/auth/logout", deps.Auth.HandleLogout)
	root.HandleFunc("POST /api/jbox/client-sync/pair", colSvc.HandleClientSyncPair)
	root.HandleFunc("GET /api/jbox/client-sync/bundle", colSvc.HandleClientSyncBundle)

	// Protected API endpoints
	api := http.NewServeMux()
	api.HandleFunc("POST /api/auth/change-password", deps.Auth.HandleChangePassword)

	// UI storage & background image
	api.HandleFunc("/api/storage", cfgSvc.HandleStorage)
	api.HandleFunc("/api/background-image", colSvc.HandleBackgroundImage)

	// Profile, subscriptions, groups, rulesets, routing & config preview
	api.HandleFunc("/api/jbox/profile", cfgSvc.HandleProfile)
	api.HandleFunc("GET /api/jbox/profile/defaults", cfgSvc.HandleProfileDefaults)
	api.HandleFunc("/api/jbox/profile/target-routing", cfgSvc.HandleTargetRouting)
	api.HandleFunc("GET /api/jbox/defaults/groups", cfgSvc.HandleDefaultsGroups)
	api.HandleFunc("GET /api/jbox/defaults/routing", cfgSvc.HandleDefaultsRouting)
	api.HandleFunc("GET /api/jbox/policies/entries", cfgSvc.HandlePoliciesEntries)
	api.HandleFunc("/api/jbox/rulesets/", cfgSvc.HandleRulesets)
	api.HandleFunc("/api/jbox/servers/port-check", cfgSvc.HandleServersPortCheck)
	api.HandleFunc("/api/jbox/servers", cfgSvc.HandleServers)
	api.HandleFunc("/api/jbox/servers/{id}", cfgSvc.HandleServerByID)

	api.HandleFunc("/api/jbox/subscriptions", cfgSvc.HandleSubscriptions)
	api.HandleFunc("POST /api/jbox/subscriptions/preview", cfgSvc.HandleSubscriptionsPreview)
	api.HandleFunc("POST /api/jbox/subscriptions/login", cfgSvc.HandleSubscriptionsPreview)
	api.HandleFunc("POST /api/jbox/subscriptions/node-share", cfgSvc.HandleSubscriptionShares)
	api.HandleFunc("PUT /api/jbox/subscriptions/order", cfgSvc.HandleSubscriptionsOrder)
	api.HandleFunc("GET /api/jbox/subscriptions/updates", cfgSvc.HandleSubscriptionsUpdates)
	api.HandleFunc("PUT /api/jbox/subscriptions/{id}", cfgSvc.HandleSubscriptionByID)
	api.HandleFunc("PATCH /api/jbox/subscriptions/{id}", cfgSvc.HandleSubscriptionByID)
	api.HandleFunc("DELETE /api/jbox/subscriptions/{id}", cfgSvc.HandleSubscriptionByID)
	api.HandleFunc("POST /api/jbox/subscriptions/{id}/refresh", cfgSvc.HandleSubscriptionByID)
	api.HandleFunc("/api/jbox/subscription-shares", cfgSvc.HandleSubscriptionShares)
	api.HandleFunc("/api/jbox/subscription-shares/{id}", cfgSvc.HandleSubscriptionShares)
	api.HandleFunc("POST /api/jbox/subscription-shares/{id}/regenerate", cfgSvc.HandleSubscriptionShares)

	api.HandleFunc("/api/jbox/groups", cfgSvc.HandleGroups)
	api.HandleFunc("GET /api/jbox/config/preview", cfgSvc.HandleConfigPreview)

	// Kernel deployment & service control
	api.HandleFunc("POST /api/jbox/deploy", kernelMgr.HandleDeploy)
	api.HandleFunc("GET /api/jbox/deploy/state", kernelMgr.HandleDeployState)
	api.HandleFunc("GET /api/jbox/service/status", kernelMgr.HandleServiceStatus)
	api.HandleFunc("POST /api/jbox/service/core/{action}", kernelMgr.HandleServiceCoreAction)
	api.HandleFunc("GET /api/jbox/kernel/version", kernelMgr.HandleKernelVersion)
	api.HandleFunc("GET /api/jbox/kernel/switch/preflight", kernelMgr.HandleKernelSwitchPreflight)
	api.HandleFunc("POST /api/jbox/kernel/switch", kernelMgr.HandleKernelSwitch)
	api.HandleFunc("GET /api/jbox/kernel/mihomo/compatibility", kernelMgr.HandleMihomoCompat)
	api.HandleFunc("DELETE /api/jbox/kernel/mihomo", kernelMgr.HandleMihomoDelete)

	// Probe, latency, node info, route & failover
	api.HandleFunc("POST /api/jbox/nodes/latency", probeMgr.HandleNodesLatency)
	api.HandleFunc("/api/jbox/probe/ai-filter", probeMgr.HandleAIFilter)
	api.HandleFunc("/api/jbox/probe/ai-filter/config", probeMgr.HandleAIFilterConfig)
	api.HandleFunc("GET /api/jbox/nodes/latency/queue", probeMgr.HandleLatencyQueue)
	api.HandleFunc("GET /api/jbox/node-quality", probeMgr.HandleNodeQuality)
	api.HandleFunc("GET /api/jbox/node-quality/scores", probeMgr.HandleNodeQualityScores)
	api.HandleFunc("GET /api/jbox/node-quality/scores/history", probeMgr.HandleNodeQualityHistory)
	api.HandleFunc("/api/jbox/node-info/", probeMgr.HandleNodeInfo)
	api.HandleFunc("/api/jbox/site-latency", probeMgr.HandleSiteLatency)
	api.HandleFunc("GET /api/jbox/site-latency/history", probeMgr.HandleSiteLatency)
	api.HandleFunc("/api/jbox/latency-history", probeMgr.HandleLatencyHistory)
	api.HandleFunc("/api/jbox/latency-history/", probeMgr.HandleLatencyHistory)
	api.HandleFunc("GET /api/jbox/failover/status", probeMgr.HandleFailoverStatus)
	api.HandleFunc("POST /api/jbox/failover/refresh", probeMgr.HandleFailoverRefresh)
	api.HandleFunc("POST /api/jbox/failover/recheck", probeMgr.HandleFailoverRefresh)
	api.HandleFunc("GET /api/jbox/business-preference/status", probeMgr.HandleBusinessPreferenceStatus)
	api.HandleFunc("POST /api/jbox/chain-proxies/latency", probeMgr.HandleChainProxiesLatency)
	api.HandleFunc("POST /api/jbox/route-test", probeMgr.HandleRouteTest)
	api.HandleFunc("POST /api/jbox/terminal-test", probeMgr.HandleRouteTest)
	api.HandleFunc("GET /api/jbox/terminal-test/capability", probeMgr.HandleRouteTest)
	api.HandleFunc("POST /api/jbox/penetration", probeMgr.HandleRouteTest)
	api.HandleFunc("/api/jbox/unlock-schedule/status", probeMgr.HandleUnlockScheduleStatus)
	api.HandleFunc("POST /api/jbox/unlock-schedule/run", probeMgr.HandleUnlockScheduleRun)

	// DNS diagnostics & filtering
	api.HandleFunc("/api/jbox/dns-filter", dnsMgr.HandleDNSFilter)
	api.HandleFunc("POST /api/jbox/dns-filter/apply", dnsMgr.HandleDNSFilter)
	api.HandleFunc("/api/jbox/dns-filter/preview", dnsMgr.HandlePreview)
	api.HandleFunc("GET /api/jbox/dns-filter/records", dnsMgr.HandleRecords)
	api.HandleFunc("GET /api/jbox/dns-filter/summary", dnsMgr.HandleSummary)
	api.HandleFunc("POST /api/jbox/dns/upstream-test", dnsMgr.HandleUpstreamTest)
	api.HandleFunc("POST /api/jbox/dns/flush-cache", dnsMgr.HandleFlushCache)
	api.HandleFunc("GET /api/jbox/dns/wan", dnsMgr.HandleWAN)
	api.HandleFunc("/api/jbox/dns/region-detect", dnsMgr.HandleRegionDetect)

	// Built-in MosDNS management, metrics, rule updates & live query logs
	api.HandleFunc("/api/jbox/mosdns/config", mosdnsMgr.HandleConfig)
	api.HandleFunc("GET /api/jbox/mosdns/status", mosdnsMgr.HandleStatus)
	api.HandleFunc("POST /api/jbox/mosdns/action", mosdnsMgr.HandleAction)
	api.HandleFunc("POST /api/jbox/mosdns/flush-cache", mosdnsMgr.HandleFlushCache)
	api.HandleFunc("POST /api/jbox/mosdns/update-rules", mosdnsMgr.HandleUpdateRules)
	api.HandleFunc("GET /api/jbox/mosdns/logs", mosdnsMgr.HandleLogs)

	// Content filter
	api.HandleFunc("/api/jbox/content-filter", cfSvc.HandleListOrCreate)
	api.HandleFunc("POST /api/jbox/content-filter/preview", cfSvc.HandlePreview)
	api.HandleFunc("POST /api/jbox/content-filter/restore-defaults", cfSvc.HandleRestoreDefaults)
	api.HandleFunc("/api/jbox/content-filter/{id}", cfSvc.HandleByID)
	api.HandleFunc("/api/jbox/content-filter/{id}/source", cfSvc.HandleSource)

	// System, traffic, backup, update & client apps
	api.HandleFunc("GET /api/jbox/system/resources", colSvc.HandleSystemResources)
	api.HandleFunc("/api/jbox/system/timezone", colSvc.HandleTimezone)
	api.HandleFunc("GET /api/jbox/diagnostics", colSvc.HandleDiagnostics)
	api.HandleFunc("GET /api/jbox/overview-links", colSvc.HandleOverviewLinks)
	api.HandleFunc("GET /api/jbox/display-links", colSvc.HandleOverviewLinks)
	api.HandleFunc("/api/jbox/tutorial-videos", colSvc.HandleTutorialVideos)
	api.HandleFunc("POST /api/jbox/tutorial-videos/refresh", colSvc.HandleTutorialVideos)
	api.HandleFunc("GET /api/jbox/update/status", colSvc.HandleUpdateStatus)
	api.HandleFunc("GET /api/jbox/update/check", colSvc.HandleUpdateCheck)
	api.HandleFunc("GET /api/jbox/update/notes", colSvc.HandleUpdateNotes)
	api.HandleFunc("POST /api/jbox/update/run", colSvc.HandleUpdateAction)
	api.HandleFunc("POST /api/jbox/update/cancel", colSvc.HandleUpdateAction)
	api.HandleFunc("/api/jbox/traffic/", colSvc.HandleTraffic)
	api.HandleFunc("/api/jbox/bandwidth", colSvc.HandleBandwidth)
	api.HandleFunc("/api/jbox/bandwidth/", colSvc.HandleBandwidth)
	api.HandleFunc("GET /api/jbox/backup", colSvc.HandleBackupExport)
	api.HandleFunc("POST /api/jbox/backup/import", colSvc.HandleBackupImport)
	api.HandleFunc("POST /api/jbox/factory-reset", colSvc.HandleFactoryReset)
	api.HandleFunc("POST /api/jbox/rollback", colSvc.HandleRollback)
	api.HandleFunc("GET /api/jbox/clients", colSvc.HandleClients)
	api.HandleFunc("DELETE /api/jbox/clients/{id}", colSvc.HandleClientDelete)
	api.HandleFunc("/api/jbox/client-config", colSvc.HandleClientConfig)
	api.HandleFunc("/api/jbox/client-config/", colSvc.HandleClientConfig)
	api.HandleFunc("/api/jbox/client-app/", colSvc.HandleClientApp)
	api.HandleFunc("/api/jbox/activation", colSvc.HandleActivation)
	api.HandleFunc("/api/jbox/icons/custom", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"icons":[],"items":[]}`))
	})
	api.HandleFunc("/api/jbox/icons/custom/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	api.HandleFunc("/api/jbox/icons/igoutu/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"icons":[],"items":[]}`))
	})

	// Multi-WAN exits, API Keys & Open API compatibility endpoints
	wanMgr.RegisterRoutes(api)
	if apiKeyMgr != nil {
		apiKeyMgr.RegisterRoutes(api)
		api.HandleFunc("GET /api/open/whoami", func(w http.ResponseWriter, r *http.Request) {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/api/jbox/api-keys/whoami"
			api.ServeHTTP(w, r2)
		})
	}
	api.HandleFunc("GET /api/open/logs/recent", colSvc.HandleRecentLogs)
	api.HandleFunc("GET /api/open/manifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"service":"jbox-panel","modules":["overview","proxies","routes","connections","logs","subscriptions","groups","routing","clients","chain","share","client_apps","dns","panel","kernel","backup","wan_exits","unlock","api_keys"]}`))
	})

	// Clash API reverse proxy (HTTP + WebSocket)
	api.HandleFunc("/api/controller", ctrlProxy.HandleHTTP)
	api.HandleFunc("/api/controller/", ctrlProxy.HandleHTTP)
	api.HandleFunc("/api/controller-ws/", ctrlProxy.HandleWS)

	sessionProtected := deps.Auth.Middleware(api)
	var protected http.Handler = sessionProtected
	if apiKeyMgr != nil {
		protected = apiKeyMgr.GuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if apikey.IsAPIKeyContext(r.Context()) {
				api.ServeHTTP(w, r)
				return
			}
			sessionProtected.ServeHTTP(w, r)
		}))
	}
	root.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/openbox/") || r.URL.Path == "/api/openbox" {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/api/jbox" + strings.TrimPrefix(r.URL.Path, "/api/openbox")
			protected.ServeHTTP(w, r2)
			return
		}
		protected.ServeHTTP(w, r)
	}))

	// Static frontend (panel/dist)
	distDir := filepath.Join(deps.RootDir, "panel", "dist")
	root.Handle("/", assets.Handler(distDir))

	return &Server{Handler: root, cancel: cancel, done: done, ctx: bgCtx}
}
