package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/gorilla/mux"
	"github.com/mitchellh/go-homedir"
	"go.etcd.io/bbolt"
	"go.uber.org/zap"

	"github.com/lorenzocamilli/lynx/pkg/api"
	"github.com/lorenzocamilli/lynx/pkg/config"
	"github.com/lorenzocamilli/lynx/pkg/db/bolt"
	"github.com/lorenzocamilli/lynx/pkg/proj"
	"github.com/lorenzocamilli/lynx/pkg/proxy"
	"github.com/lorenzocamilli/lynx/pkg/proxy/intercept"
	"github.com/lorenzocamilli/lynx/pkg/reqlog"
	"github.com/lorenzocamilli/lynx/pkg/scope"
	"github.com/lorenzocamilli/lynx/pkg/sender"
	"github.com/lorenzocamilli/lynx/pkg/sse"
)

var version = "0.0.0"

const (
	// shutdownTimeout bounds the shared serving/handler/persistence teardown
	// budget. A timeout returns an error; late cleanup still owns the database.
	shutdownTimeout = 10 * time.Second

	// readHeaderTimeout bounds how long the server waits for request headers.
	readHeaderTimeout = 20 * time.Second
)

func run(ctx context.Context, cfg config.Config, logger *zap.Logger) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Restore default signal behavior once shutdown starts, so a second
	// interrupt can force termination even if storage is unresponsive.
	restore := context.AfterFunc(ctx, stop)
	defer restore()
	dataDir, err := homedir.Expand("~/.lynx")
	if err != nil {
		return fmt.Errorf("expand application data directory: %w", err)
	}
	return runWithDataDir(ctx, cfg, logger, dataDir)
}

// runWithDataDir keeps startup tests isolated from the operator's token/CA/DB.
func runWithDataDir(ctx context.Context, cfg config.Config, logger *zap.Logger, dataDir string) (err error) {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	if ctx.Err() != nil {
		return nil
	}
	mainLogger := logger.Named("main")

	host := cfg.Host
	addr := net.JoinHostPort(host, strconv.Itoa(cfg.Port))
	url := "http://" + addr
	// Bind synchronously: report failure before creating persistent state.
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	defer listener.Close()

	caCertFile := filepath.Join(dataDir, "lynx_cert.pem")
	caKeyFile := filepath.Join(dataDir, "lynx_key.pem")
	dbFilePath := filepath.Join(dataDir, "lynx.db")
	adminToken, err := loadOrCreateToken(filepath.Join(dataDir, "token"))
	if err != nil {
		return fmt.Errorf("load or create admin token: %w", err)
	}

	caCert, caKey, err := proxy.LoadOrCreateCA(caKeyFile, caCertFile)
	if err != nil {
		return fmt.Errorf("load or create CA key pair: %w", err)
	}

	dbLogger := logger.Named("boltdb").Sugar()
	boltOpts := *bbolt.DefaultOptions
	boltOpts.Timeout = shutdownTimeout
	boltOpts.Logger = &bolt.Logger{SugaredLogger: dbLogger}

	boltDB, err := bolt.OpenDatabase(dbFilePath, &boltOpts)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	setupOwnsDB := true
	var reqLogService *reqlog.Service
	var p *proxy.Proxy
	defer func() {
		if !setupOwnsDB {
			return
		}
		if p != nil {
			err = errors.Join(err, p.Shutdown(context.Background()))
		}
		if reqLogService != nil {
			err = errors.Join(err, reqLogService.Shutdown(context.Background()))
		}
		err = errors.Join(err, boltDB.Close())
	}()

	scope := &scope.Scope{}

	broadcaster := sse.NewBroadcaster()

	reqLogService = reqlog.NewService(reqlog.Config{
		Scope:         scope,
		Repository:    boltDB,
		Logger:        logger.Named("reqlog").Sugar(),
		Broadcaster:   broadcaster,
		MaxBodyBytes:  cfg.MaxBodyBytes,
		RedactHeaders: cfg.RedactHeaders,
	})

	interceptService := intercept.NewService(intercept.Config{
		Logger:      logger.Named("intercept").Sugar(),
		Broadcaster: broadcaster,
	})

	senderService := sender.NewService(sender.Config{
		Scope:            scope,
		Repository:       boltDB,
		ReqLogService:    reqLogService,
		InterceptService: interceptService,
	})

	projService, err := proj.NewService(proj.Config{
		Repository:       boltDB,
		InterceptService: interceptService,
		ReqLogService:    reqLogService,
		SenderService:    senderService,
		Scope:            scope,
	})
	if err != nil {
		return fmt.Errorf("create projects service: %w", err)
	}

	p, err = proxy.NewProxy(proxy.Config{
		CACert: caCert,
		CAKey:  caKey,
		Logger: logger.Named("proxy").Sugar(),
	})
	if err != nil {
		return fmt.Errorf("create proxy: %w", err)
	}

	p.UseRequestModifier(reqLogService.RequestModifier)
	p.UseResponseModifier(reqLogService.ResponseModifier)
	p.UseRequestModifier(interceptService.RequestModifier)
	p.UseResponseModifier(interceptService.ResponseModifier)

	fsSub, err := fs.Sub(adminContent, "admin")
	if err != nil {
		return fmt.Errorf("construct admin file system: %w", err)
	}

	adminHandler := http.FileServer(http.FS(fsSub))
	adminRouter := mux.NewRouter().SkipClean(true).StrictSlash(true)
	boundary := newAdminBoundary(host, cfg.Port)
	// Boundary checks run outside the router, before bootstrap, redirects or
	// authentication. Neither a hostile Host nor Origin may read the token.
	adminRouter.Use(newAuthMiddleware(adminToken))

	// Bootstrap: no bearer required; protected by admin Host/origin checks
	// and the default loopback bind. Non-loopback exposure remains unsafe.
	adminRouter.Path("/api/token").Methods(http.MethodGet).HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, adminToken)
	})

	// GraphQL server.
	gqlEndpoint := "/api/graphql/"
	adminRouter.Path(gqlEndpoint).Handler(api.HTTPHandler(&api.Resolver{
		ProjectService:    projService,
		RequestLogService: reqLogService,
		InterceptService:  interceptService,
		SenderService:     senderService,
	}, gqlEndpoint))

	// SSE event stream.
	adminRouter.Path("/api/events").Handler(sse.Handler(broadcaster))

	// CA certificate download endpoint (DER-encoded, importable by browsers).
	adminRouter.Path("/api/ca.crt").HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		w.Header().Set("Content-Disposition", `attachment; filename="lynx_ca.crt"`)
		_, _ = w.Write(caCert.Raw)
	})

	// Saved settings remain separate from this process's startup configuration.
	settings := newSettingsHandler(filepath.Join(dataDir, "config.yaml"), cfg, mainLogger)
	adminRouter.Path("/api/settings").Methods(http.MethodGet, http.MethodPost).Handler(settings)

	adminRouter.PathPrefix("").Handler(adminHandler)

	httpServer := &http.Server{
		Addr:    addr,
		Handler: boundary.handler(adminRouter, p),
		// ReadHeaderTimeout bounds the header-read phase to mitigate slow-header
		// (Slowloris) attacks. It only applies before a CONNECT tunnel is hijacked,
		// so it doesn't cap long-lived proxy connections or streamed bodies.
		ReadHeaderTimeout: readHeaderTimeout,
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
		ErrorLog:          zap.NewStdLog(logger.Named("http")),
	}

	mainLogger.Info(fmt.Sprintf("Lynx (v%v) is running on %v ...", version, addr))
	mainLogger.Info(fmt.Sprintf("\x1b[%dm%s\x1b[0m", uint8(32), "Get started at "+url))
	mainLogger.Info(fmt.Sprintf("Admin token: %s", adminToken))

	setupOwnsDB = false // runtime now owns database closure, including timeouts.
	app := serverRuntime{
		server: httpServer, proxy: p, intercept: interceptService,
		logs: reqLogService, closeDB: boltDB.Close,
	}
	return app.serve(ctx, listener)
}
