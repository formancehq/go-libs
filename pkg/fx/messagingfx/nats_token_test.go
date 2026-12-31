package messagingfx_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/nats-io/jwt/v2"
	natsServer "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/formancehq/go-libs/v5/pkg/fx/messagingfx"
	"github.com/formancehq/go-libs/v5/pkg/messaging/publish"
	logging "github.com/formancehq/go-libs/v5/pkg/observe/log"
)

// authCallout is a NATS server delegating authentication to an in-process
// auth callout, which accepts a single token at a time.
type authCallout struct {
	url string

	mu       sync.Mutex
	token    string
	lifetime time.Duration
	rejected int
}

func (c *authCallout) accept(token string, lifetime time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token, c.lifetime, c.rejected = token, lifetime, 0
}

func (c *authCallout) rejections() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rejected
}

func (c *authCallout) authorize(request *jwt.AuthorizationRequestClaims, account nkeys.KeyPair) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	response := jwt.NewAuthorizationResponseClaims(request.UserNkey)
	response.Audience = request.Server.ID
	if request.ConnectOptions.Token != c.token {
		c.rejected++
		response.Error = "invalid token"
		return response.Encode(account)
	}

	user := jwt.NewUserClaims(request.UserNkey)
	user.Audience = "APP"
	if c.lifetime > 0 {
		user.Expires = time.Now().Add(c.lifetime).Unix()
	}
	encoded, err := user.Encode(account)
	if err != nil {
		return "", err
	}
	response.Jwt = encoded
	return response.Encode(account)
}

func newAuthCallout(t *testing.T) *authCallout {
	t.Helper()

	account, err := nkeys.CreateAccount()
	require.NoError(t, err)
	issuer, err := account.PublicKey()
	require.NoError(t, err)

	configFile := filepath.Join(t.TempDir(), "server.conf")
	require.NoError(t, os.WriteFile(configFile, []byte(fmt.Sprintf(`
listen: 127.0.0.1:-1
jetstream { store_dir: %q }
accounts {
  AUTH { users: [ { user: auth, password: auth } ] }
  APP { jetstream: enabled }
  SYS {}
}
system_account: SYS
authorization {
  auth_callout { issuer: %q, account: AUTH, auth_users: [ auth ] }
}`, t.TempDir(), issuer)), 0o600))
	options, err := natsServer.ProcessConfigFile(configFile)
	require.NoError(t, err)
	options.NoLog, options.NoSigs = true, true

	server, err := natsServer.NewServer(options)
	require.NoError(t, err)
	server.Start()
	t.Cleanup(server.Shutdown)
	require.True(t, server.ReadyForConnections(5*time.Second))

	callout := &authCallout{url: server.ClientURL()}
	conn, err := nats.Connect(callout.url, nats.UserInfo("auth", "auth"))
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	_, err = conn.Subscribe("$SYS.REQ.USER.AUTH", func(msg *nats.Msg) {
		request, err := jwt.DecodeAuthorizationRequestClaims(string(msg.Data))
		if err != nil {
			t.Errorf("decoding authorization request: %v", err)
			return
		}
		response, err := callout.authorize(request, account)
		if err != nil {
			t.Errorf("encoding authorization response: %v", err)
			return
		}
		_ = msg.Respond([]byte(response))
	})
	require.NoError(t, err)
	require.NoError(t, conn.Flush())

	return callout
}

func natsCommand(t *testing.T, args ...string) *cobra.Command {
	t.Helper()

	cmd := &cobra.Command{}
	publish.AddFlags("testing", cmd.Flags())
	require.NoError(t, cmd.ParseFlags(append([]string{"--" + publish.PublisherNatsEnabledFlag}, args...)))
	return cmd
}

func TestNatsTokenFileSurvivesExpiryAndRotation(t *testing.T) {
	t.Parallel()

	callout := newAuthCallout(t)
	callout.accept("first", 2*time.Second)
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("first\n"), 0o600))

	var (
		conn      *nats.Conn
		publisher message.Publisher
	)
	app := fxtest.New(t,
		messagingfx.PublishModuleFromFlags(natsCommand(t,
			"--"+publish.PublisherNatsURLFlag, callout.url,
			"--"+publish.PublisherNatsReconnectWaitFlag, "10ms",
			"--"+publish.PublisherNatsTokenFileFlag, tokenFile,
		), false),
		fx.Supply(fx.Annotate(logging.Testing(), fx.As(new(logging.Logger)))),
		fx.Populate(&conn, &publisher),
		fx.NopLogger,
	)
	app.RequireStart()
	defer app.RequireStop()
	require.NoError(t, publisher.Publish("topic", publish.NewMessage(context.Background(), publish.EventMessage{})))

	// The server closes the connection once the token expires. nats.go gives up
	// after two consecutive authentication errors by default.
	callout.accept("second", 0)
	require.Eventually(t, func() bool { return callout.rejections() > 3 }, 10*time.Second, 10*time.Millisecond)
	require.False(t, conn.IsClosed())

	require.NoError(t, os.WriteFile(tokenFile, []byte("second\n"), 0o600))
	require.Eventually(t, conn.IsConnected, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, publisher.Publish("topic", publish.NewMessage(context.Background(), publish.EventMessage{})))
}

func TestNatsTokenFileExcludesNkeyFile(t *testing.T) {
	t.Parallel()

	app := fx.New(
		messagingfx.PublishModuleFromFlags(natsCommand(t,
			"--"+publish.PublisherNatsTokenFileFlag, "token",
			"--"+publish.PublisherNatsNkeyFileFlag, "nkey",
		), false),
		fx.NopLogger,
	)
	require.ErrorContains(t, app.Err(), "mutually exclusive")
}
