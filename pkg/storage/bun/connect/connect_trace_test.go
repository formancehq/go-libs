package connect

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/bun"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	logging "github.com/formancehq/go-libs/v5/pkg/observe/log"
	"github.com/formancehq/go-libs/v5/pkg/storage/bun/debug"
)

func TestOpenSQLDBTraceFormattedQueries(t *testing.T) {
	type sensitiveRow struct {
		bun.BaseModel  `bun:"table:connections"`
		Name           string          `bun:",pk"`
		Config         json.RawMessage `bun:"type:jsonb"`
		InitialCursor  []byte
		OverrideConfig json.RawMessage `bun:"type:jsonb"`
		AppliedConfig  json.RawMessage `bun:"type:jsonb"`
		ExecutorStatus json.RawMessage `bun:"type:jsonb"`
	}
	row := &sensitiveRow{
		Name:           "test-connection",
		Config:         json.RawMessage(`{"token":"config-sentinel"}`),
		InitialCursor:  []byte("cursor-sentinel"),
		OverrideConfig: json.RawMessage(`{"token":"override-sentinel"}`),
		AppliedConfig:  json.RawMessage(`{"token":"applied-sentinel"}`),
		ExecutorStatus: json.RawMessage(`{"token":"executor-sentinel"}`),
	}
	// PostgreSQL renders bytea values as hex, while JSONB values contain the text.
	sentinels := []string{"config-sentinel", hex.EncodeToString(row.InitialCursor), "override-sentinel", "applied-sentinel", "executor-sentinel"}
	for _, formatted := range []bool{false, true} {
		t.Run(fmt.Sprintf("formatted=%t", formatted), func(t *testing.T) {
			exporter := tracetest.NewInMemoryExporter()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() {
				otel.SetTracerProvider(previous)
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Errorf("shutdown tracer provider: %v", err)
				}
			})

			server := startFakePG(t, math.MaxInt64)
			ctx := context.Background()
			db, err := OpenSQLDB(ctx, ConnectionOptions{
				DatabaseSourceName:   server.dsn() + "&default_query_exec_mode=simple_protocol",
				MaxIdleConns:         1,
				RedactQueryTelemetry: !formatted,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })

			if _, err := db.NewInsert().Model(row).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := db.NewUpdate().Model(row).WherePK().Exec(ctx); err != nil {
				t.Fatal(err)
			}

			statements := 0
			for _, span := range exporter.GetSpans() {
				attrs := attribute.NewSet(span.Attributes...)
				statement, ok := attrs.Value("db.statement")
				if !ok {
					continue
				}
				statements++
				if _, ok := attrs.Value("db.operation"); !ok {
					t.Error("query span missing operation")
				}
				if !strings.Contains(statement.AsString(), "connections") {
					t.Error("query span missing table name")
				}
				if !formatted && !strings.Contains(statement.AsString(), "?") {
					t.Error("query span missing template placeholders")
				}
				for _, sentinel := range sentinels {
					if present := strings.Contains(statement.AsString(), sentinel); present != formatted {
						t.Errorf("sentinel present in db.statement = %t, want %t", present, formatted)
					}
				}
			}
			if statements != 2 {
				t.Fatalf("got %d query statement spans, want 2", statements)
			}
		})
	}
}

func TestQueryTelemetryConstraintError(t *testing.T) {
	const sentinel = "constraint-secret-sentinel"
	var response bytes.Buffer
	fakePGWriteMsg(&response, 'E', func(b *bytes.Buffer) {
		for _, field := range []struct {
			tag   byte
			value string
		}{
			{'S', "ERROR"}, {'C', "23505"},
			{'M', "duplicate key value violates unique constraint " + sentinel},
			{'D', "Key (config)=(" + sentinel + ") already exists."},
		} {
			b.WriteByte(field.tag)
			b.WriteString(field.value)
			b.WriteByte(0)
		}
		b.WriteByte(0)
	})
	fakePGWriteReady(&response)

	for _, redact := range []bool{false, true} {
		t.Run(fmt.Sprintf("redact=%t", redact), func(t *testing.T) {
			exporter := tracetest.NewInMemoryExporter()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			previous := otel.GetTracerProvider()
			previousTracer := tracer
			otel.SetTracerProvider(provider)
			tracer = provider.Tracer("pgx-test")
			t.Cleanup(func() {
				tracer = previousTracer
				otel.SetTracerProvider(previous)
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Errorf("shutdown tracer provider: %v", err)
				}
			})
			var logs bytes.Buffer
			ctx := logging.ContextWithLogger(context.Background(), logging.NewDefaultLogger(&logs, true, false, false))
			debugHook := debug.NewQueryHook()
			server := startFakePGWithQueryError(t, math.MaxInt64, response.Bytes())
			db, err := OpenSQLDB(ctx, ConnectionOptions{
				DatabaseSourceName:   server.dsn() + "&default_query_exec_mode=simple_protocol",
				MaxIdleConns:         1,
				RedactQueryTelemetry: redact,
			}, debugHook)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			logs.Reset()
			_, err = db.ExecContext(ctx, "INSERT INTO connections (config) VALUES (?)", sentinel)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23505" || !strings.Contains(pgErr.Detail, sentinel) {
				t.Fatal("application must receive the original PostgreSQL constraint error")
			}
			if logs.Len() != 0 {
				t.Fatal("disabled SQL debug hook produced log output")
			}
			bunError, pgxError := false, false
			for _, span := range exporter.GetSpans() {
				var messages []string
				for _, event := range span.Events {
					attrs := attribute.NewSet(event.Attributes...)
					if message, ok := attrs.Value("exception.message"); ok {
						messages = append(messages, message.AsString())
					}
				}
				if len(messages) == 0 {
					continue
				}
				for _, message := range messages {
					if leaked := strings.Contains(message, sentinel); leaked == redact {
						t.Errorf("error span %q leaked sentinel = %t, want %t", span.Name, leaked, !redact)
					}
					if !strings.Contains(message, "23505") {
						t.Errorf("error span %q lost SQLSTATE", span.Name)
					}
				}
				switch span.Name {
				case "INSERT":
					bunError = true
					if leaked := strings.Contains(span.Status.Description, sentinel); leaked == redact {
						t.Errorf("Bun error status leaked sentinel = %t, want %t", leaked, !redact)
					}
				case "query":
					pgxError = true
				}
			}
			if !bunError || !pgxError {
				t.Fatal("expected both Bun and pgx exception spans")
			}

			// A caller-supplied debug hook is outside the privacy option; the FX module
			// does not install its debug hook when redaction is enabled.
			debugHook.Debug = true
			if _, err := db.ExecContext(ctx, "INSERT INTO connections (config) VALUES (?)", sentinel); err == nil {
				t.Fatal("expected constraint error")
			}
			if !strings.Contains(logs.String(), sentinel) {
				t.Fatal("expected an explicitly enabled caller SQL debug hook to log raw values")
			}
		})
	}
}
