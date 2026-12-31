package publish_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/formancehq/go-libs/v5/pkg/messaging/publish"
	logging "github.com/formancehq/go-libs/v5/pkg/observe/log"
)

func TestNATSTokenFileOptionReadsFileOnEachConnect(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(path, []byte("first\n"), 0o600))

	var readErrors []error
	options := nats.GetDefaultOptions()
	require.NoError(t, publish.NATSTokenFileOption(path, func(err error) {
		readErrors = append(readErrors, err)
	})(&options))
	require.True(t, options.IgnoreAuthErrorAbort)
	require.Equal(t, "first", options.TokenHandler())

	require.NoError(t, os.WriteFile(path, []byte("second"), 0o600))
	require.Equal(t, "second", options.TokenHandler())
	require.Empty(t, readErrors)

	require.NoError(t, os.Remove(path))
	require.Empty(t, options.TokenHandler())
	require.Len(t, readErrors, 1)
	require.ErrorIs(t, readErrors[0], os.ErrNotExist)
}

func TestNATSTokenFileOptionRejectsUnusableFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "token")
	options := nats.GetDefaultOptions()
	require.ErrorIs(t, publish.NATSTokenFileOption(path, nil)(&options), os.ErrNotExist)

	require.NoError(t, os.WriteFile(path, []byte(" \n"), 0o600))
	require.ErrorContains(t, publish.NATSTokenFileOption(path, nil)(&options), "is empty")
}

// nats.go reports authentication errors, such as an expired token, without a subscription.
func TestNatsDefaultCallbacksAsyncErrorWithoutSubscription(t *testing.T) {
	t.Parallel()

	callbacks := publish.NewNatsDefaultCallbacks(logging.Testing(), func() error { return nil })
	require.NotPanics(t, func() {
		callbacks.AsyncErrorCB(&nats.Conn{}, nil, nats.ErrAuthExpired)
		callbacks.AsyncErrorCB(&nats.Conn{}, &nats.Subscription{Subject: "subject"}, errors.New("slow consumer"))
	})
}
