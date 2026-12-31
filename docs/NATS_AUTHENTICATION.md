# NATS authentication with a Kubernetes service account

`--publisher-nats-token-file` (`PUBLISHER_NATS_TOKEN_FILE`) authenticates to NATS
with the token stored in a file. It is meant for clusters whose auth callout
verifies OIDC tokens, such as
[nats-oidc-callout](https://github.com/sylr/nats-oidc-callout): a pod then
connects with a projected service account token and needs no NATS secret.

The flag cannot be combined with `--publisher-nats-nkey-file`, nor with a token in
the NATS URL. Services that build their own connection can pass
`publish.NATSTokenFileOption` to `nats.Connect`.

## Pod

Project a token with the audience the callout accepts. The default service
account token targets the API server and must not be used.

```yaml
spec:
  serviceAccountName: ledger
  containers:
  - name: ledger
    env:
    - name: PUBLISHER_NATS_ENABLED
      value: "true"
    - name: PUBLISHER_NATS_URL
      value: tls://nats.example.com:4222
    - name: PUBLISHER_NATS_TOKEN_FILE
      value: /var/run/secrets/nats/token
    volumeMounts:
    - name: nats-token
      mountPath: /var/run/secrets/nats
      readOnly: true
  volumes:
  - name: nats-token
    projected:
      sources:
      - serviceAccountToken:
          path: token
          audience: nats://example
          expirationSeconds: 3600
```

Mount the volume without `subPath`, which would prevent the token from being
rotated. The token is a bearer credential: use TLS.

## Callout policy

Trust the issuer of the Kubernetes cluster and match the service account. On top
of the topics, JetStream needs its API, acknowledgement and inbox subjects:

```yaml
rules:
- name: ledger
  match:
    issuer: https://cluster-oidc-issuer.example.com
    sub: system:serviceaccount:formance:ledger
  grant:
    account: APP
    publish:
      allow: ["ledger", "$JS.API.>", "$JS.ACK.ledger.>"]
    subscribe:
      allow: ["_INBOX.>"]
```

`$JS.API.>` covers every stream of the account; narrow it when several services
share one.

## Token expiry

The callout caps the connection lifetime to the token expiry, so the server
disconnects the client each time its token expires. The client reads the file
again and reconnects with the rotated token. Keep reconnection enabled
(`--publisher-nats-max-reconnect=-1`, the default).

- At startup, a missing or empty file and a rejected token are fatal.
- Afterwards, authentication errors and read failures are logged and retried
  until `--publisher-nats-max-reconnect` is reached. Without a token file,
  nats.go closes the connection after two consecutive authentication errors from
  the same server, which stops the service. With one, a callout outage does not,
  but neither does a revoked service account: alert on the logged errors.
