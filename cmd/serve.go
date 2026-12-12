package cmd

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"

	"tripwire/app/alert"
	"tripwire/app/daily"
	"tripwire/app/docs"
	"tripwire/app/eval"
	"tripwire/app/inspect"
	"tripwire/app/market"
	"tripwire/app/news"
	"tripwire/app/rule"
	"tripwire/app/system"
	"tripwire/platform/config"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
	"tripwire/platform/twelvedata"
	"tripwire/web"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP API, the stream engine and the daily runner",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return serve(cmd.Context(), config.FromEnv())
		},
	})
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

func serve(parent context.Context, cfg config.Config) error {
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := newLogger(cfg.LogLevel)
	started := time.Now()

	database, err := db.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = database.Close() }()
	boots, err := db.Boot(ctx, database)
	if err != nil {
		return err
	}

	limiter := twelvedata.NewLimiter(cfg.CreditsPerMinute)
	client := twelvedata.NewClient(cfg.RESTBase, cfg.APIKey, limiter, log)

	engine := market.NewService(log, market.NewRepository(database), market.APIHistory{Client: client}, nil)
	stream := twelvedata.NewStream(cfg.WSURL, cfg.APIKey, log, engine.StreamTicks)
	engine.SetSubscriber(stream)

	data := daily.NewData(client)
	runner := daily.NewRunner(log, data, daily.NewRepository(database))
	newsRunner := news.NewRunner(log, news.PressReleases{Client: client}, data, news.NewRepository(database))
	ruleRepo := rule.NewRepository(database)
	rules := rule.NewService(ruleRepo, map[rule.Mode]rule.Runner{rule.ModeStream: engine, rule.ModeDaily: runner, rule.ModeNews: newsRunner})
	alertRepo := alert.NewRepository(database)

	stored, err := rules.All(ctx)
	var skipped *rule.SkippedError
	if errors.As(err, &skipped) {
		log.Warn("stored rules not loaded", "ids", skipped.IDs, "err", skipped.First)
	} else if err != nil {
		return err
	}
	runner.Load(stored)
	newsRunner.Load(stored)
	if user := os.Getenv("DEMO_USER"); user != "" {
		go func() {
			select { // once the engine is up
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Second):
			}
			keepDemo(ctx, log, rules, user)
		}()
	}

	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	router.NoRoute(func(c *gin.Context) { httpx.Error(c, http.StatusNotFound, "no such endpoint; see /openapi.json") })
	router.NoMethod(func(c *gin.Context) {
		httpx.Error(c, http.StatusMethodNotAllowed, "method not allowed; see /openapi.json")
	})
	rule.NewController(rules).Register(router)
	alert.NewController(alert.NewService(alertRepo)).Register(router)
	daily.NewController(daily.NewService(data), rules).Register(router)
	eval.NewController(engine, cfg.EvalToken).Register(router)
	inspect.NewController(rules, engine, runner).Register(router)
	docs.Controller{}.Register(router)
	system.NewController(system.Counters{Engine: engine, Stream: stream, Limiter: limiter, Daily: runner, News: newsRunner, Alerts: alertRepo, Started: started, Boots: boots}).Register(router)
	web.Register(router)

	srv := &http.Server{Addr: cfg.Addr, Handler: router, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	errc := make(chan error, 2)
	// Listen first: health answers while the engine restores its state.
	go func() {
		log.Info("listening", "addr", cfg.Addr, "api_key", cfg.APIKey != "", "eval_token", cfg.EvalToken != "")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	go func() { errc <- engine.Run(ctx, stored) }()
	go stream.Run(ctx)
	go runner.Run(ctx, cfg.DailyWorkers)
	go newsRunner.Run(ctx)

	select {
	case <-ctx.Done():
	case err := <-errc:
		if err != nil {
			log.Error("fatal", "err", err)
			stop()
			return err
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}
