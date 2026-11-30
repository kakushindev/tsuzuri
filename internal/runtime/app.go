package runtime

import (
	"context"
	"errors"
	"net/url"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"
	"go.uber.org/zap"
	"tsuzuri/internal/content"
	"tsuzuri/internal/editorial"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/views"
)

type mode string

type config struct {
	database, storage, studio, addr, origin string
}

func loadConfig() (config, error) {
	get := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	c := config{os.Getenv("DATABASE_URL"), get("STORAGE_DIR", "data"), get("STUDIO_DIR", "studio/dist"), get("HTTP_ADDR", ":8080"), os.Getenv("PUBLIC_ORIGIN")}
	if c.database == "" {
		return config{}, errors.New("DATABASE_URL is required")
	}
	if c.origin != "" {
		u, err := url.Parse(c.origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || c.origin != u.Scheme+"://"+u.Host {
			return config{}, errors.New("PUBLIC_ORIGIN must be scheme://host[:port], e.g. https://cms.example.com")
		}
	}
	return c, nil
}

func newLogger(m mode, lc fx.Lifecycle) (*zap.Logger, error) {
	cfg := zap.NewProductionConfig()
	cfg.OutputPaths = []string{"stdout"}
	cfg.DisableStacktrace = true
	logger, err := cfg.Build(zap.Fields(zap.String("mode", string(m))))
	if err != nil {
		return nil, err
	}
	lc.Append(fx.StopHook(func() { _ = logger.Sync() })) // stdout pipes do not support fsync.
	return logger, nil
}

func newPool(c config, lc fx.Lifecycle) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(c.database)
	if err != nil {
		return nil, errors.New("invalid DATABASE_URL")
	}
	cfg.MaxConns = 8
	cfg.ConnConfig.ConnectTimeout = 3 * time.Second
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, errors.New("cannot initialize database pool")
	}
	lc.Append(fx.StopHook(pool.Close))
	return pool, nil
}

// Options composes exactly one process mode; constructors do not start listeners or loops.
func Options(name string) fx.Option {
	var start fx.Option
	switch name {
	case "api":
		start = fx.Invoke(startV2API)
	case "api-v1":
		// The v1 API, kept only while its packages are retired.
		start = fx.Options(fx.Provide(identity.New, content.New, editorial.New, views.New), fx.Invoke(startAPI))
	case "worker":
		start = fx.Invoke(startWorker)
	default:
		return fx.Error(errors.New("unknown service mode"))
	}
	return fx.Options(fx.Supply(mode(name)), fx.Provide(loadConfig, newLogger, newPool, newTelemetry, newDependencies), fx.WithLogger(func(l *zap.Logger) fxevent.Logger { return &fxevent.ZapLogger{Logger: l} }), fx.StartTimeout(15*time.Second), fx.StopTimeout(15*time.Second), start)
}
