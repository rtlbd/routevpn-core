# Unit Testing

```bash
make test        # go test -count=1 ./...
make test-race   # with the race detector
```

- No network or database. Use `httptest`, in-memory fakes of the interfaces
  a package defines, and `config.FromMap` for configuration.
- Pure policy code must be unit-tested exhaustively. Examples:
  `queue.Backoff.Delay`, `queue.decide`, `middleware.ResolveClientIP`,
  config validation.
- Loggers in tests: `logger.Discard()`, or `logger.New(&buf, …)` when
  asserting log content (for example redaction).
- Metrics: use a fresh `prometheus.NewRegistry()` per test, and
  `testutil.ToFloat64` / `GatherAndLint`.
- Integration tests in the same package skip cleanly when their environment
  variables are unset, so `make test` always works offline.
