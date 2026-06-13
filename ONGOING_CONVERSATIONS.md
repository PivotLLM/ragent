# Ongoing Conversation Design

## Summary

`ragent` currently works as a one-shot bridge:

```text
stdin -> ragent -> ssh -tt -> remote interactive program -> stdout
```

That is enough for a single prompt/response, but it drops the remote process after each request. For real agent conversations, we need to keep the SSH session, remote TTY, and remote program alive so the caller can send follow-up messages into the same context.

This matters when the remote agent replies with a question, asks for clarification, or accumulates useful context over multiple turns. A new SSH command per prompt does not preserve that state.

## Options

### 1. Long-Lived `ragent` Process Over Stdio

The caller starts `ragent` once and communicates with it over stdin/stdout using a framed protocol.

Example:

```text
caller <-> ragent serve <-> ssh -tt <-> remote agent
```

A simple JSON Lines protocol would work:

```json
{"id":"1","type":"send","text":"What is 2+2?"}
{"id":"1","type":"response","text":"4"}
{"id":"2","type":"send","text":"Why?"}
{"id":"2","type":"response","text":"Because 2 plus 2 equals 4."}
{"type":"close"}
```

Pros:

- Simple to implement.
- Easy to embed from another process.
- One local process maps cleanly to one remote conversation.
- Avoids daemon lifecycle and session registry complexity.

Cons:

- If the parent process exits, the conversation is gone.
- Sharing one conversation across multiple local clients is awkward.
- Multiple conversations require multiple `ragent` processes.

### 2. Local Daemon With Unix Socket

Run a local `ragentd` daemon that owns long-lived SSH/TTY sessions. Short-lived clients connect to it over a Unix socket.

Example:

```text
ragent send <session> "answer this"
        |
        v
Unix socket -> ragentd -> ssh -tt -> remote agent
```

Pros:

- Supports multiple named sessions.
- Callers can disconnect and reconnect.
- Easier to list, inspect, close, and time out sessions.
- Better for multiple local processes sharing the same remote conversation.

Cons:

- More moving parts.
- Needs session IDs, lifecycle management, cleanup, permissions, and socket protocol.
- Harder to embed directly into another application.

### 3. Library API Only

Expose the long-lived session behavior as Go packages and let callers compile it directly.

Example API shape:

```go
session, err := session.New(...)
reply, err := session.Send(ctx, "What is 2+2?")
reply, err = session.Send(ctx, "Why?")
err = session.Close()
```

Pros:

- Best fit for applications that compile `ragent` directly.
- Keeps `main()` minimal.
- Makes lifecycle explicit for the embedding application.

Cons:

- Does not provide a standalone multi-client service.
- Each embedding application must decide how to expose sessions.

### 4. Hybrid

Build the reusable session package first, then layer interfaces on top:

- Current one-shot CLI uses the session package for one request.
- `ragent serve` uses the same package for JSONL over stdio.
- A later `ragentd` daemon uses the same package for Unix socket sessions.

Pros:

- Keeps the core engineering work reusable.
- Lets us add ongoing conversations quickly without locking into daemon design too early.
- Preserves the option to embed directly in other Go applications.
- Keeps `main()` thin.

Cons:

- Requires careful package boundaries now.
- Some daemon-specific choices still need to be made later.

## Recommendation

Use the hybrid approach.

The next implementation step should be a reusable long-lived session package, likely `pkg/session`, with a functional-options `New()` constructor.

Suggested API:

```go
type Session struct {
    // owns ssh process, stdin/stdout/stderr pipes, transcript, and state
}

func New(options ...Option) (*Session, error)

func (s *Session) Send(ctx context.Context, text []byte) ([]byte, error)
func (s *Session) Close() error
```

Then add:

```text
ragent serve
```

as a JSONL stdio protocol for ongoing conversations.

This gets us persistent sessions quickly and keeps the path open for a daemon later.

## Key Design Points

### Keep the Remote Process Alive

SSH connection reuse alone is not enough. OpenSSH ControlMaster can keep the SSH transport warm, but it does not preserve the remote Claude process state.

For a real conversation, `ragent` must keep this alive:

```text
ssh -tt eric@host /path/to/agent
```

and continue writing to that process's stdin.

### Use Framing Between Caller and `ragent`

Plain stdin/stdout is ambiguous for multiple turns. Use JSON Lines so each request and response is framed.

Minimum message types:

```json
{"id":"1","type":"send","text":"hello"}
{"id":"1","type":"response","text":"hi"}
{"id":"2","type":"error","error":"timeout waiting for response"}
{"type":"close"}
```

### Maintain Terminal State

For TUI programs, response detection is not just reading lines. The session needs:

- Rolling raw terminal transcript.
- Cleaned terminal text projection.
- Prompt/readiness detection.
- Per-request response boundary tracking.
- Output extraction rules.

The current Claude-specific readiness and answer extraction code should move behind interfaces or configuration so other interactive tools can define their own markers.

### Multiple Instances

Multiple independent conversations can be handled by multiple `Session` values in-process or multiple `ragent serve` processes. A daemon can later multiplex these with session IDs.

### Timeouts

There should be separate timeouts for:

- Starting SSH.
- Waiting for remote program readiness.
- Waiting for a response after sending a request.
- Idle completion after response output.
- Session lifetime or inactivity cleanup.

## Proposed Phases

### Phase 1: Extract Session Core

- Move long-lived SSH/TTY lifecycle into `pkg/session`.
- Keep stdin open across multiple sends.
- Keep rolling transcript state.
- Preserve current one-shot CLI behavior by creating a session, sending once, closing.

### Phase 2: Add `ragent serve`

- Add JSONL stdio protocol.
- One `ragent serve` process owns one conversation.
- Support `send`, `close`, and structured errors.

### Phase 3: Add Session Manager/Daemon

- Add `ragentd` or `ragent daemon`.
- Use Unix socket transport.
- Support session create/list/send/close.
- Add idle cleanup and per-session logs/metadata.

## Open Questions

- Should response extraction be configured per program, or should we ship named adapters such as `claude`?
- Should `ragent serve` start exactly one session, or accept a `start` message and then create sessions dynamically?
- Should daemon session IDs be user-provided, generated, or both?
- How should logs handle raw TTY output, since it can include prompts, paths, and possibly secrets?
- Should sessions be recoverable after local client disconnect, or only after daemon adoption?

## Short Recommendation

Build `pkg/session` first, then implement `ragent serve` using JSON Lines over stdio. Defer the Unix socket daemon until the session behavior and protocol are stable.
