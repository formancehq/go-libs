package storagefx

import (
	"bytes"
	"context"
	"database/sql/driver"
	"fmt"
	"strings"
	"testing"

	"github.com/uptrace/bun"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	logging "github.com/formancehq/go-libs/v5/pkg/observe/log"
	"github.com/formancehq/go-libs/v5/pkg/storage/bun/connect"
	"github.com/formancehq/go-libs/v5/pkg/storage/bun/debug"
)

func TestBunConnectModuleQueryPrivacy(t *testing.T) {
	const sentinel = "debug-secret-sentinel"
	for _, redact := range []bool{false, true} {
		t.Run(fmt.Sprintf("redact=%t", redact), func(t *testing.T) {
			var logs bytes.Buffer
			logger := logging.NewDefaultLogger(&logs, true, false, false)
			var db *bun.DB
			app := fxtest.New(t,
				fx.Provide(func() logging.Logger { return logger }),
				BunConnectModule(connect.ConnectionOptions{
					Connector:            func(string) (driver.Connector, error) { return queryPrivacyConnector{}, nil },
					RedactQueryTelemetry: redact,
				}, true),
				fx.Populate(&db),
			)
			app.RequireStart()
			defer app.RequireStop()
			logs.Reset()
			ctx := logging.ContextWithLogger(context.Background(), logger)
			if _, err := db.ExecContext(debug.WithDebug(ctx), "INSERT INTO connections (config) VALUES (?)", sentinel); err != nil {
				t.Fatal(err)
			}
			if leaked := strings.Contains(logs.String(), sentinel); leaked == redact {
				t.Errorf("SQL debug log leaked sentinel = %t, want %t", leaked, !redact)
			}
		})
	}
}

type queryPrivacyConnector struct{}

func (queryPrivacyConnector) Connect(context.Context) (driver.Conn, error) {
	return queryPrivacyDriver{}, nil
}

func (queryPrivacyConnector) Driver() driver.Driver { return queryPrivacyDriver{} }

type queryPrivacyDriver struct{}

func (queryPrivacyDriver) Open(string) (driver.Conn, error)    { return queryPrivacyDriver{}, nil }
func (queryPrivacyDriver) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (queryPrivacyDriver) Close() error                        { return nil }
func (queryPrivacyDriver) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (queryPrivacyDriver) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(1), nil
}
