# ragent

`ragent` is a small daemon and client for sending prompts to interactive AI CLIs on remote machines. It uses Go SSH, starts or reuses a remote `tmux` session, sends keystrokes to the configured application, and returns the detected response. Because the application keeps running inside `tmux`, callers can resume the same conversation after the local client exits, the SSH connection drops, or the local daemon restarts.

The normal persistent flow is:

```sh
ragent daemon serve

echo "what is the capital of Canada" \
  | ragent -insecure-skip-verify eric@127.0.0.1:claude -p

echo "how many people live there?" \
  | ragent -insecure-skip-verify -r <session-id> -p
```

Persistent responses are JSON:

```json
{"type":"response","session":"abc123","target":"eric@127.0.0.1","text":"Ottawa\n"}
```

## How It Works

`ragent daemon serve` listens over HTTP(S), by default at `https://127.0.0.1:7727`.

Clients do not send arbitrary commands in normal mode. They send an SSH target, an application name, and text. The daemon resolves the application name against its configured allowlist:

```json
{
  "type": "send",
  "target": "eric@127.0.0.1",
  "application": "claude",
  "text": "reply with ok"
}
```

The daemon then:

1. Creates a durable local session ID.
2. Resolves `application` to a daemon-owned command and fixed args.
3. Connects to the target using Go SSH.
4. Creates or reuses a remote `tmux` session named from the session ID.
5. Sends the prompt to the application in `tmux`.
6. Reads response output from the remote tmux log.
7. Persists local session metadata under `state_dir`.

After a daemon restart, a client can resume by session ID:

```json
{
  "type": "send",
  "session": "abc123",
  "text": "continue"
}
```

## Build And Test

Run the full test suite and regression checks:

```sh
./test.sh
```

Build the CLI:

```sh
go build ./cmd/ragent
```

Install it somewhere on `PATH`:

```sh
install -m 0755 ragent /usr/local/bin/ragent
```

## Configuration

Configuration precedence is:

1. Explicit CLI flags
2. `--config <file>`
3. `RAGENT_CONFIG=<file>`
4. Individual environment variables
5. Binary/package defaults

If no config file or env config is supplied, the `ragent` binary creates `~/.ragent` with editable defaults from [cmd/ragent/main.go](cmd/ragent/main.go). The importable Go package has no AI-CLI defaults unless the importing app passes `ragent.Defaults`.

Example config:

```json
{
  "listen": "https://127.0.0.1:7727",
  "state_dir": "/home/eric/.local/state/ragent",
  "remote_log_dir": "/tmp/ragent/sessions",
  "applications": {
    "claude": {
      "command": "claude",
      "args": ["--dangerously-skip-permissions"]
    },
    "codex": {
      "command": "codex"
    }
  },
  "identity_files": ["/home/eric/.ssh/id_ed25519"],
  "known_hosts": "/home/eric/.ssh/known_hosts",
  "connect_timeout": "15s",
  "timeout": "10m",
  "idle_timeout": "5s",
  "request_delay": "750ms",
  "tty": true,
  "auto_confirm": true,
  "clean_tty_output": true
}
```

Important fields:

- `listen`: HTTP or HTTPS daemon URL. Bare `host:port` values are treated as HTTPS.
- `state_dir`: local daemon state, including session records and generated TLS certs.
- `tls_cert`, `tls_key`: optional HTTPS certificate/key paths. If omitted for HTTPS, the daemon creates a self-signed certificate in `state_dir`.
- `remote_log_dir`: directory on the SSH target used for tmux output logs and remote session markers.
- `applications`: allowlist of application names to fixed daemon-owned command lines.
- `identity_files`: optional SSH private keys.
- `known_hosts`: optional known_hosts path.

### Environment Configuration

For simple service deployments, a config file is optional:

```ini
Environment=RAGENT_LISTEN=https://0.0.0.0:7727
Environment=RAGENT_TLS_CERT=/etc/ragent/tls.crt
Environment=RAGENT_TLS_KEY=/etc/ragent/tls.key
Environment=RAGENT_STATE_DIR=/var/lib/ragent
Environment=RAGENT_APPLICATIONS=claude=/usr/local/bin/claude --dangerously-skip-permissions;codex=/usr/local/bin/codex
```

For richer deployments:

```ini
Environment=RAGENT_CONFIG=/etc/ragent/config.json
```

`RAGENT_APPLICATIONS` is a semicolon-separated allowlist. Each entry is:

```text
name=/path/to/command arg1 "arg with spaces"
```

The daemon owns the complete command line. Normal clients only select `name`.

## Installing The Daemon

Create a daemon user and state directory if desired:

```sh
useradd --system --home /var/lib/ragent --shell /usr/sbin/nologin ragent
install -d -o ragent -g ragent -m 0700 /var/lib/ragent
install -d -o ragent -g ragent -m 0755 /etc/ragent
```

Create `/etc/ragent/config.json`:

```json
{
  "listen": "https://0.0.0.0:7727",
  "state_dir": "/var/lib/ragent",
  "remote_log_dir": "/tmp/ragent/sessions",
  "applications": {
    "claude": {
      "command": "/usr/local/bin/claude",
      "args": ["--dangerously-skip-permissions"]
    }
  }
}
```

Example systemd unit at `/etc/systemd/system/ragent.service`:

```ini
[Unit]
Description=ragent daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ragent
Group=ragent
Environment=RAGENT_CONFIG=/etc/ragent/config.json
ExecStart=/usr/local/bin/ragent daemon serve
Restart=on-failure
RestartSec=2s

[Install]
WantedBy=multi-user.target
```

Enable and start:

```sh
systemctl daemon-reload
systemctl enable --now ragent.service
systemctl status ragent.service
```

For a self-signed daemon certificate, clients must either trust the generated cert or opt into insecure verification for development/testing:

```sh
ragent -insecure-skip-verify ...
```

## Command Line Use

### One-shot mode

One-shot mode runs a direct request without the local daemon:

```sh
echo "reply with ok" \
  | ragent eric@127.0.0.1 /usr/local/bin/my-tool --interactive
```

### Persistent daemon mode

Start the daemon:

```sh
ragent daemon serve
```

Start a new persistent conversation:

```sh
echo "what is the capital of Canada" \
  | ragent -insecure-skip-verify eric@127.0.0.1:claude -p
```

Resume a session:

```sh
echo "how many people live there?" \
  | ragent -insecure-skip-verify -r abc123 -p
```

List sessions:

```sh
ragent daemon -insecure-skip-verify list
```

Close a session and kill its managed remote tmux session:

```sh
ragent daemon -insecure-skip-verify close -session abc123
```

Send a raw daemon request:

```sh
ragent daemon -insecure-skip-verify request \
  '{"type":"list"}'
```

Daemon client flags:

```text
-config string               config file path
-listen string               daemon HTTP(S) URL
-tls-cert string             TLS certificate path for serve
-tls-key string              TLS key path for serve
-state-dir string            daemon state directory
-timeout duration            client request timeout
-insecure-skip-verify        skip TLS verification for client requests
```

## HTTP API

The daemon accepts JSON over:

```text
POST /v1/request
```

Example:

```sh
curl -k https://127.0.0.1:7727/v1/request \
  -H 'content-type: application/json' \
  -d '{"id":"1","type":"send","target":"eric@127.0.0.1","application":"claude","text":"reply with ok"}'
```

Request fields:

```json
{
  "id": "optional caller id",
  "type": "send | list | close",
  "target": "ssh target for a new session",
  "application": "daemon-configured application for a new session",
  "session": "session ID for resume or close",
  "text": "message to send"
}
```

Response examples:

```json
{"id":"1","type":"response","session":"abc123","target":"eric@127.0.0.1","text":"ok\n"}
{"type":"sessions","sessions":[{"id":"abc123","target":"eric@127.0.0.1","program":"/usr/local/bin/claude","tmux_session":"ragent-abc123"}]}
{"type":"closed","session":"abc123","target":"eric@127.0.0.1"}
```

Normal clients cannot supply arbitrary `program` or `program_args`; the daemon rejects that by default. Applications must be configured daemon-side.

## Go Client Package

Go programs can import the root package:

```go
import "github.com/PivotLLM/ragent"
```

Create a client:

```go
client, err := ragent.NewClient(
	ragent.WithAddress("https://worker.example.com:7727"),
	ragent.WithInsecureSkipVerify(true), // only for self-signed/dev use
)
if err != nil {
	return err
}
```

Start a session:

```go
resp, err := client.Start(ctx, "eric@127.0.0.1", "claude", "what is the capital of Canada?")
if err != nil {
	return err
}
fmt.Println(resp.Session)
fmt.Print(resp.Text)
```

Resume:

```go
followup, err := client.Resume(ctx, resp.Session, "how many people live there?")
```

List and close sessions:

```go
sessions, err := client.List(ctx)
_, err = client.Close(ctx, resp.Session)
```

Applications can be managed programmatically:

```go
err = client.AddApplication("", "mytool", ragent.ApplicationConfig{
	Command: "/opt/bin/mytool",
	Args:    []string{"--interactive"},
})
apps, err := client.ListApplications("")
err = client.RemoveApplication("", "mytool")
```

Importing applications can provide their own config defaults:

```go
client, err := ragent.NewClient(
	ragent.WithDefaults(ragent.Defaults{
		Applications: map[string]ragent.ApplicationConfig{
			"mytool": {
				Command: "/opt/bin/mytool",
				Args:    []string{"--interactive"},
			},
		},
	}),
)
```

The importable package does not hardcode `claude`, `codex`, `gemini`, or any other AI CLI. Those defaults are only supplied by the `ragent` binary.

## Security Model

The daemon is intentionally an allowlisted application launcher:

- Clients select `application`, not arbitrary command lines.
- The daemon owns executable paths and fixed command-line args.
- Session IDs map to daemon-owned metadata under `state_dir`.
- HTTPS is supported; self-signed certs are generated only when explicit cert paths are not provided.
- Use `-insecure-skip-verify` only when you knowingly accept a self-signed cert.

If you expose the daemon beyond localhost, put normal network controls around it and use a trusted certificate.

## Layout

- `cmd/ragent`: single CLI binary and binary-specific defaults.
- `client.go`: public Go client facade.
- `pkg/ragentd`: HTTP(S) daemon, config, session registry, client implementation.
- `pkg/agent`: request orchestration.
- `pkg/sshclient`: Go SSH transport.
- `pkg/tmux`: remote tmux control.
- `test.sh`: standard test command.
