package service

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

// Cancel at Fx's final context check if readiness was published during startup.
// This models a waiter cancelling immediately after Ready, independently of
// goroutine scheduling.
type cancelOnReadyContext struct {
	context.Context
	cancel context.CancelFunc
}

func (ctx cancelOnReadyContext) Err() error {
	select {
	case <-Ready(ctx.Context):
		ctx.cancel()
	default:
	}
	return ctx.Context.Err()
}

func TestReadyAllowsImmediateCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(ContextWithLifecycle(context.Background()))
	defer cancel()
	cmd := &cobra.Command{}
	AddFlags(cmd.Flags())
	cmd.SetContext(cancelOnReadyContext{Context: ctx, cancel: cancel})

	stopped := make(chan struct{})
	app := New(io.Discard, fx.Invoke(func(lc fx.Lifecycle) {
		lc.Append(fx.Hook{
			OnStart: func(context.Context) error { return nil },
			OnStop: func(context.Context) error {
				close(stopped)
				return nil
			},
		})
	}))
	done := make(chan error, 1)
	go func() { done <- app.Run(cmd) }()

	select {
	case <-Ready(ctx):
		cancel()
	case err := <-done:
		t.Fatalf("app exited before readiness: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("app did not become ready")
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("app did not stop")
	}
	select {
	case <-stopped:
	default:
		t.Fatal("stop hook did not run")
	}
}

func TestFailedStartupDoesNotSignalReady(t *testing.T) {
	ctx := ContextWithLifecycle(context.Background())
	cmd := &cobra.Command{}
	AddFlags(cmd.Flags())
	cmd.SetContext(ctx)

	startErr := errors.New("startup failed")
	app := New(io.Discard, fx.Invoke(func(lc fx.Lifecycle) {
		lc.Append(fx.Hook{
			OnStart: func(context.Context) error { return startErr },
		})
	}))
	err := app.Run(cmd)
	require.ErrorIs(t, err, ErrStartFailed)
	require.ErrorIs(t, err, startErr)
	select {
	case <-Ready(ctx):
		t.Fatal("failed startup signalled readiness")
	default:
	}
}
