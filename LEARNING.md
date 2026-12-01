# Learning Rekiln

## Starting point

- About three years working in C on a telecom PCRF node: bug fixes and feature development.
- Familiar with Go, but no implementation experience yet; currently learning Docker.
- Target: AI infrastructure engineering.
- Available time: 2–3 hours on weekdays, with longer weekend sessions of around 6 hours.

`plan.md` is the long-term engineering design. This document breaks it into learning milestones. We will adjust the pace after the first two milestones; these are not delivery promises.

## How we work

For each feature: explain the problem, agree on behavior, implement a small part, review it, exercise failure cases, then explain the design in your own words.

You implement the learning exercise unless you ask me to take it. I help with concepts, hints, debugging, reviews, and explicitly delegated implementation. If I write code, we walk through its behavior and tradeoffs before moving on.

Keep a short engineering journal after each session:

- What changed and why?
- What failed, and how did I find the cause?
- What evidence shows the feature works?
- What can I explain without looking at the code?

## Milestones

| Milestone | Working result | Concepts to learn | Evidence to keep |
| --- | --- | --- | --- |
| 1. Go service | Local HTTP server with a health endpoint | Modules, packages, structs, errors, HTTP handlers | Requests and responses; explanation of request flow |
| 2. Container lifecycle | Create, inspect, and delete a sandbox through the service | Images versus containers, Docker API, ownership and cleanup | Lifecycle demo and failed-operation behavior |
| 3. Command execution | Execute a command and return stdout, stderr, and exit status | Argument vectors, streams, contexts, deadlines, cancellation | Successful command, nonzero exit, timeout, cleanup |
| 4. Bounded execution | Resource limits and default-disabled sandbox networking | CPU, memory, PIDs, filesystem boundaries, threat model | Checks that configured limits actually take effect |
| 5. Agent integration | An agent fixes a small broken repository using Rekiln APIs | Tool contracts, orchestration versus execution, reproducible demos | Patch, test results, and execution log |
| 6. Scheduling and measurement | Bounded queue, concurrency limits, clean warm pool | Goroutines, synchronization, backpressure, latency measurement | Cold/warm benchmarks with method and limitations |
| 7. Recovery and checkpoints | Restore a workspace and recover metadata after restart | Persistence, consistency boundaries, state transitions | Restore and restart demonstrations |
| 8. Branching and verification | Compare independent candidate fixes | Isolation, deterministic verification, artifact provenance | Reproducible comparison and validated result |

Basic execution limits and cleanup belong in early sandbox work. Milestone 4 deepens and verifies those protections. The order above splits the larger phases in `plan.md` into teachable increments; it does not replace their contracts.

Start resume and interview practice after each milestone. Add resume claims only for implemented and verified behavior. Start with a reliable core demo before pursuing every advanced feature.

## Session structure

A weekday session can use roughly 20 minutes for concepts, 60–90 minutes for implementation, and the remaining time for debugging, review, and notes. Use longer weekend sessions for integration work and failure experiments. End each session at a small, understandable checkpoint.

## First exercise: a Go HTTP service

Goal: understand how a request reaches your Go code and becomes an HTTP response. Docker is not needed for this exercise.

Create these files yourself:

```text
go.mod
cmd/rekiln-server/main.go
```

Use a local learning module path such as `github.com/montugol32/rekiln`. From the project root, `go run ./cmd/rekiln-server` should start a server listening on `127.0.0.1:8080`.

Required behavior:

1. `GET /healthz` returns status 200, a JSON content type, and `{"status":"ok"}` (a trailing newline is fine).
2. An unknown path returns status 404.
3. A non-GET request to `/healthz` returns status 405 and an `Allow: GET` header.
4. A failure to start the server is logged and produces a nonzero process exit status.

Use the Go standard library. Keep it in one source file for now. Use a struct for the JSON response and encode it with `encoding/json`. We will add shutdown behavior and more structure as separate exercises.

Suggested steps:

1. Initialize the module with `go mod init github.com/montugol32/rekiln`.
2. Write a minimal `package main` and `func main()`.
3. Add a handler and register it on an HTTP request multiplexer.
4. Implement the path and method behavior above.
5. Start the server and handle its returned error.
6. Format your code with `gofmt -w cmd/rekiln-server/main.go`.

Useful names to investigate: `http.NewServeMux`, `http.HandleFunc` (or the mux's `HandleFunc` method), `http.ListenAndServe`, `http.ResponseWriter`, `*http.Request`, and `json.NewEncoder`. Choose one mux and register the handler on that mux.

Verify manually in a second terminal while the server runs:

```sh
curl -i http://127.0.0.1:8080/healthz
curl -i http://127.0.0.1:8080/missing
curl -i -X POST http://127.0.0.1:8080/healthz
```

Also start a second copy while the first is running. Observe how it reports the occupied port. Stop both processes when finished.

Before review, try explaining:

- What do `go.mod`, `package main`, and `func main()` each do?
- What is the role of the multiplexer?
- Why must response headers be set before writing the response body?
- How do a returned Go error and an HTTP error response differ?
- What work does this health check prove is functioning? What does it leave unchecked?

Bring your code or the exact error to the next review. A partial attempt is enough; explaining your reasoning is part of the exercise.

## Second exercise: graceful shutdown

The first exercise's implementation has been reviewed: the response encoder logs request errors without stopping the process, the 405 response includes `Allow: GET`, and the package compiles. Next, learn how the server stops.

Goal: on Ctrl+C or SIGTERM, stop accepting new connections, allow active requests to finish within five seconds, and then exit. Keep the health endpoint's behavior.

New concepts:

- A goroutine runs a function concurrently with other Go code. A `go` statement starts one; it is not a promise that the function has finished.
- A channel carries a value between goroutines. Here it carries the server's returned error back to the main goroutine.
- A context carries cancellation and deadlines. Cancellation signals that work should stop; code must cooperate with it.

Implementation steps:

1. Replace the convenience call `http.ListenAndServe` with an explicit `http.Server` using the same address and mux. Set `ReadHeaderTimeout` to five seconds so a client cannot take unlimited time to send headers.
2. Use `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)` to obtain a context canceled by either signal. Defer the returned stop function.
3. Create an error channel with capacity one. Start `server.ListenAndServe()` in a goroutine and send its returned error to that channel. The buffer lets the goroutine report its result even while main is performing shutdown.
4. In main, use `select` to wait for either the server error or the signal context's `Done()` channel. A startup failure must be reported immediately and exit nonzero, even if no signal arrives.
5. When a signal arrives, create a fresh five-second timeout context from `context.Background()` and defer its cancel function. Do not derive it from the signal context: that context has already been canceled.
6. Call `server.Shutdown` with the timeout context. It closes listeners and waits for active requests. If it fails or times out, log the error, call `server.Close()` to force connections closed, and report shutdown failure with a nonzero exit status.
7. Collect the result from the server error channel. Use `errors.Is(err, http.ErrServerClosed)` to distinguish the expected shutdown result from a real serving failure. Successful shutdown should exit zero.

Control flow sketch (not Go syntax):

```text
create server, signal context, and buffered error channel
start serving in a goroutine
wait for:
    server error -> report startup/serving failure
    signal -> shutdown with a fresh deadline
              force close if shutdown fails
              collect the serving result
              report success or failure
```

Keep cleanup in mind: `log.Fatal` and `os.Exit` skip deferred functions. One possible structure is a `run() error` function that owns startup, shutdown, and deferred cleanup; main logs a returned error and exits nonzero. You can use that structure if it makes the flow clearer.

For manual checks, build a binary with `go build -o /tmp/rekiln-learning ./cmd/rekiln-server` and run `/tmp/rekiln-learning`. Using the binary makes signals and exit codes easier to observe than using `go run`.

Acceptance checks:

- The three HTTP checks from exercise one still work.
- Ctrl+C stops the server and the shell's `echo $?` reports zero.
- SIGTERM also triggers shutdown (send it to the PID of this exercise's binary).
- A second instance exits nonzero promptly when the first occupies the port.
- For a temporary manual experiment, make the health handler take two seconds. Start a request, wait until it enters the handler, then send SIGTERM. The request should complete before the server exits. Remove the artificial delay afterward.

Before review, explain why main must wait for shutdown to finish, why `http.ErrServerClosed` is expected, and why the shutdown context needs a fresh parent.
