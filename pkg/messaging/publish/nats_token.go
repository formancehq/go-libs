package publish

import (
	"fmt"
	"os"
	"strings"

	"github.com/nats-io/nats.go"
)

// NATSTokenFileOption authenticates with the token stored in path, typically a
// Kubernetes projected service account token verified by a NATS auth callout.
//
// The file is read again on every (re)connect, so a token rotated in place is
// picked up. It must be readable and non-empty when connecting for the first
// time. Later read failures are passed to onError (which may be nil), and fail
// that connection attempt only.
//
// The server closes the connection when the token expires, and rejects clients
// while the auth callout is unavailable. Reconnection must therefore stay
// enabled; authentication errors do not abort it, nats.MaxReconnects still does.
func NATSTokenFileOption(path string, onError func(error)) nats.Option {
	return func(o *nats.Options) error {
		if _, err := readNATSTokenFile(path); err != nil {
			return err
		}
		if err := nats.IgnoreAuthErrorAbort()(o); err != nil {
			return err
		}
		return nats.TokenHandler(func() string {
			token, err := readNATSTokenFile(path)
			if err != nil && onError != nil {
				onError(err)
			}
			return token
		})(o)
	}
}

func readNATSTokenFile(path string) (string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the path comes from the operator
	if err != nil {
		return "", fmt.Errorf("reading NATS token file: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", fmt.Errorf("NATS token file %q is empty", path)
	}
	return token, nil
}
