# S3 runtime URL base spike: one placeholder rewritten at startup

Status: implemented without the fallback. The production shell is built under the
placeholder `/__boxset_base__`; the Go loader validates `BOXSET_URL_BASE` before it
listens and rewrites the served document and assets to the configured base. The
accepted SvelteKit routing stays in force; the plain Vite SPA fallback was not
taken.

## Contract

| Item | Value | Owner |
| --- | --- | --- |
| Environment variable | `BOXSET_URL_BASE` | `internal/server/base.go` |
| Accepted forms | empty string or an absolute path, for example `/media` | `internal/server/base.go` |
| Longest accepted base | 128 bytes | `maxBaseLen` in `internal/server/base.go` |
| Normalization | a trailing slash is removed; `/` becomes the empty base | `normalizeBase` |
| Refused | relative values, `//`, repeated or trailing slashes, `.`/`..` components, spaces, percent-encoding, `?`, `#`, `\`, `:`, `;` and non-ASCII bytes | `normalizeBase`, `ErrBaseInvalid` |
| Build placeholder | `/__boxset_base__` | `internal/server/shell.go` |
| Bases exercised | empty (root) and `/media` | shell and server tests |

A bad base is refused at construction, before a listener exists. There is no
headless or fallback mode: an unusable embedded shell is `ErrShellMissing` or
`ErrShellInconsistent`, never a blank page.

## What the loaded shell does

- The startup document's inline bootstrap is rewritten to the configured base, and
  the Content-Security-Policy script hashes are computed after that rewrite. The
  served document therefore contains no `__boxset_base__` marker.
- Every admitted hashed asset is served at `<base>/_app/immutable/...` with
  `Cache-Control: public, max-age=31536000, immutable`, `Vary: Accept-Encoding`
  and `X-Content-Type-Options: nosniff`; `_app/version.json` revalidates with
  `no-cache`.
- Deep links fall back to the SPA entry under the base; unknown API paths never
  reach the shell and answer 401 only where the API contract says so.
- A precompressed sibling is chosen by `Accept-Encoding`; the identity body is byte
  for byte the raw file.
- The cookie path and the browser-facing API paths follow the base (`/media` in the
  preview installation), and the real binary test starts the server under
  `BOXSET_URL_BASE=/media`, reaches `ready` there and serves the rewritten shell.

## Evidence

Source: `internal/server/base.go`, `internal/server/shell.go`,
`internal/server/compress.go`, `internal/server/serve.go`.

Deterministic tests in `internal/server`:

| Test | What it shows |
| --- | --- |
| `TestBaseNormalization` | the accepted forms and every refusal above |
| `TestShellLoaderRefusals` | a stray marker or unusable build is refused, not served |
| `TestShellRewriteAndHashes` | both bases, no leftover marker, rewritten script and hash agreement |
| `TestShellOnlyListedRoutes` | only listed shell routes answer; unknown and malformed paths are refused |
| `TestImmutableAssetHeaders` | immutable assets, revalidating version file, font licensing asset (needs a built SPA) |
| `TestPrecompressedNegotiation` | the negotiated encoding is the byte-identical sibling |
| `TestShellRewriteOfRealBuild` | the built shell, both bases, real rewritten bytes (needs a built SPA) |

The real-binary paths are in `cmd/boxset/serve_integration_test.go`.
`TestServeRefusesBadBaseBeforeListen` shows a bad base refused before listen, then
a fresh server under `/media` reaching `ready` and serving `/media/` with the
rewritten base. `TestServeProxyConfiguration` runs setup and sign-in under
`BOXSET_URL_BASE=/media` and checks the issued cookie path is `/media`.

The tests that need a built SPA are browser/build gates; a run of them is not
claimed by this record. The normalization and loader tests are deterministic and
need no browser.

```sh
scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -v ./internal/server -run '^(TestBaseNormalization|TestShellLoaderRefusals|TestShellRewriteAndHashes|TestShellOnlyListedRoutes|TestPrecompressedNegotiation)$'
```

No latency, load or memory number is claimed for the base rewrite; the work is one
bounded string replacement per served document and a table lookup per asset.
