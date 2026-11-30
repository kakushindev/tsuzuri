package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.uber.org/fx"
	"go.uber.org/zap"
	"tsuzuri/internal/database"
)

func startWorker(lc fx.Lifecycle, d *dependencies, l *zap.Logger) {
	var cancel context.CancelFunc
	done := make(chan struct{})
	lc.Append(fx.Hook{OnStart: func(context.Context) error {
		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		go func() {
			defer close(done)
			checks := time.NewTicker(30 * time.Second)
			jobs := time.NewTicker(time.Second)
			defer checks.Stop()
			defer jobs.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-jobs.C:
					processOutbox(ctx, d, l)
				case <-checks.C:
					scope, span := d.tele.tracer.Start(ctx, "worker.check_dependencies")
					err := d.check(scope)
					ok := err == nil
					if !ok {
						span.SetStatus(codes.Error, "dependencies unavailable")
					}
					d.tele.checks.Add(scope, 1, metric.WithAttributes(attribute.Bool("ready", ok)))
					fields := []zap.Field{zap.Bool("ready", ok), zap.String("trace_id", span.SpanContext().TraceID().String()), zap.String("span_id", span.SpanContext().SpanID().String())}
					if err != nil {
						l.Warn("worker dependency check", append(fields, zap.Error(err))...)
					} else {
						l.Info("worker dependency check", fields...)
					}
					span.End()
				}
			}
		}()
		return nil
	}, OnStop: func(ctx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}})
}

func processOutbox(ctx context.Context, d *dependencies, log *zap.Logger) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var id, kind, itemID, traceparent string
	var revision *int64
	query, args, buildErr := database.Dialect.From(database.CMS(database.Outbox)).
		Select(goqu.Cast(goqu.C("id"), "text"), goqu.C("kind"), goqu.Cast(goqu.C("item_id"), "text"),
			goqu.C("revision"), goqu.Func("coalesce", goqu.C("traceparent"), "")).
		Where(goqu.C("processed_at").IsNull()).Order(goqu.C("created_at").Asc(), goqu.C("id").Asc()).
		ForUpdate(exp.SkipLocked).Limit(1).Prepared(true).ToSQL()
	if buildErr != nil {
		return
	}
	err = tx.QueryRow(ctx, query, args...).Scan(&id, &kind, &itemID, &revision, &traceparent)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		return
	}
	carrier := propagation.MapCarrier{}
	if traceparent != "" {
		carrier.Set("traceparent", traceparent)
	}
	parent := otel.GetTextMapPropagator().Extract(ctx, carrier)
	scope, span := d.tele.tracer.Start(parent, "worker."+kind)
	update, args, buildErr := database.Dialect.Update(database.CMS(database.Outbox)).
		Set(goqu.Record{"processed_at": goqu.Func("clock_timestamp")}).
		Where(goqu.C("id").Eq(id)).Prepared(true).ToSQL()
	if buildErr != nil {
		span.SetStatus(codes.Error, "outbox update failed")
		span.End()
		return
	}
	if _, err = tx.Exec(scope, update, args...); err != nil {
		span.SetStatus(codes.Error, "outbox update failed")
		span.End()
		return
	}
	if err = tx.Commit(scope); err != nil {
		span.SetStatus(codes.Error, "outbox commit failed")
		span.End()
		return
	}
	log.Info("outbox processed", zap.String("job_id", id), zap.String("kind", kind), zap.String("item_id", itemID),
		zap.String("trace_id", span.SpanContext().TraceID().String()), zap.String("span_id", span.SpanContext().SpanID().String()))
	span.End()
}
