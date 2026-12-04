# gearkit

The parts every Gear shares, so that each Gear repository holds only its own work. See the Gear rules in launchpad (`docs/platform/gears.md`).

| Folder | What | Used by |
| --- | --- | --- |
| `go/` | Go module `github.com/ZhijieGears/gearkit/go`: standalone entry point (`serve --socket PATH` or `--port N`, `--ui`, `version`), `/healthz`, `/manifest`, the `Gear-Timeout` header (remaining time budget in milliseconds, applied as the request deadline), problem responses (RFC 9457 with `code` and `retryable`) for errors the generated server raises, graceful shutdown, JSON logs | Go Gears |

Other languages and shared contract fragments are added when the first Gear that needs them is built.

## Errors

Every error body is `application/problem+json` with `type`, `status`, `code` and `retryable`:

| Code | Status | Retryable | When |
| --- | --- | --- | --- |
| `gear.invalid_request` | 4xx | no | the body does not decode or breaks the contract; a bad `Gear-Timeout` |
| `gear.not_found`, `gear.method_not_allowed` | 404, 405 | no | not an operation of the contract |
| `gear.timeout` | 504 | yes | the caller's time budget ran out |
| `gear.internal` | 500 | no | anything unexpected; the cause is logged, not returned |

## Versions

Tags are `go/vX.Y.Z` for the Go module. Go 1.27.2; generated servers come from ogen v1.27.0.

## License

Apache-2.0.
