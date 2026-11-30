package runtime

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"
	"go.uber.org/zap"
)

type mode string

type config struct {
	database, storage, studio, addr, origin string
	maxConns                                int // DATABASE_MAX_CONNS, the pool size
}

func loadConfig() (config, error) {
	get := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	c := config{database: os.Getenv("DATABASE_URL"), storage: get("STORAGE_DIR", "data"), studio: get("STUDIO_DIR", "studio/dist"), addr: get("HTTP_ADDR", ":8080"), origin: os.Getenv("PUBLIC_ORIGIN")}
	if c.database == "" {
		return config{}, errors.New("DATABASE_URL is required")
	}
	c.maxConns = 16
	if v := os.Getenv("DATABASE_MAX_CONNS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 2 || n > 1000 {
			return config{}, errors.New("DATABASE_MAX_CONNS must be a number from 2 to 1000")
		}
		c.maxConns = n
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
	cfg.MaxConns = int32(c.maxConns)
	cfg.ConnConfig.ConnectTimeout = 3 * time.Second
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, errors.New("cannot initialize database pool")
	}
	lc.Append(fx.StopHook(pool.Close))
	return pool, nil
}

// Options composes the API process; constructors do not start listeners.
func Options(name string) fx.Option {
	if name != "api" {
		return fx.Error(errors.New("unknown service mode"))
	}
	return fx.Options(fx.Supply(mode(name)), fx.Provide(loadConfig, newLogger, newPool, newTelemetry, newDependencies),
		fx.WithLogger(func(l *zap.Logger) fxevent.Logger { return &fxevent.ZapLogger{Logger: l} }),
		fx.StartTimeout(15*time.Second), fx.StopTimeout(15*time.Second), fx.Invoke(startV2API))
}
