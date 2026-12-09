# Series provider contract: bounded TMDB season decode

This record fixes the supported first provider subset and the facts that remain
unproved. It is not a captured exchange, a deployed-conformance claim or a
completeness proof. Every fixture the tests use is labelled synthetic; the
supplied development key is neither needed nor used by these proofs.

## Supported subset

One TMDB v3 season-details read: `GET /tv/{series_id}/season/{season_number}`,
requested as `tmdb_default`, carrying language and representation scope. The
official API3 reference (updated 2025-10-01) declares top-level `id`,
`season_number` and `episodes`, and episode `id`, `show_id`, `season_number`,
`episode_number` and `air_date`. Documentation establishes declared shape only.

Admission caps are Boxset limits, not provider guarantees:

| Bound | Value |
| --- | --- |
| Raw body | 1 MiB |
| Episodes per page | 500 |
| JSON nesting | 64 |
| Cache entries | 512 |
| Cache bytes | 32 MiB |
| Content freshness | 120 s |

An over-cap input is refused; it is never truncated into success.

## Normalization rules

- A season page is always `enumeration=partial`. A request boolean or one valid
  season cannot mint completeness, initialization or removal.
- Episode identity comes from the exact JSON token, never `float64`; quoted,
  fractional, exponent, overflow, missing, null and zero forms are refused.
  `9007199254740993` stays exact.
- `show_id` must equal the requested series; top-level and episode season
  numbers must equal the requested season; coordinates must be unique and
  bounded; duplicate identities are refused.
- `air_date` that is calendar-valid becomes date precision with source date and
  no instant or zone; absent, null or empty becomes unknown; malformed values
  and timestamps are refused. No midnight is invented.
- Requested TVDB aired, alternate or group order is unsupported. The decoder
  never relabels default as aired, and a TMDB observation never switches an
  established TVDB authority.
- Correspondence is prepared, not applied. A verified same-provider identity
  matches one canonical episode; equal numbers alone never merge. Changed
  coordinates are ambiguous and require review.

## Evidence mapping

`metadata.ReadSeriesPage` returns bounded raw bytes with the exact request and
acquisition lineage. Library copies that lineage into `SourceEvidence`:

| Transport fact | Normalized field |
| --- | --- |
| Provider, API version, source reference | `Provider`, `APIVersion`, `SourceRef` |
| Body provenance digest/subject | `InputSHA256` and normalized subject check |
| Body observed time | `FetchedAt` |
| Cache state | `CacheState` |
| Revalidation time | `RevalidatedAt`, only when actually observed |
| Configuration revision, language, representation | same-named fields |

A hit, stale retention or failed refresh keeps the original acquisition time.
Byte-identical reacquisition after eviction is a new acquisition with a new
time; a digest alone never substitutes old evidence. A body whose digest does
not match its evidence is refused. Cache scope includes provider, series,
season, order, language, representation, configuration revision and a digest of
the reading credential.

## Remaining unsupported or unproved facts

- **U01 Conditional revalidation.** The shared outbound seam cannot attach
  `If-None-Match` or `If-Modified-Since`, and classifies a 304 as a rejected
  read. The reader keeps a `CacheRevalidated` branch for a transport that admits
  the answer, but no current path produces it; a 304 today retains the body as
  stale evidence. A conditional-headers binding remains external to this slice.
- **U02 Provider revision.** No admitted source binding exists for a provider
  revision, so `SourceRevision` stays empty. An `ETag`, `Last-Modified`, local
  configuration revision or input digest is never copied into it.
- **U03 Whole-catalogue enumeration.** One decoded season proves no complete
  series catalogue, aired-order coordinates or episode-page terminal signal.
  TVDB aired enumeration, authentication and change feeds remain unproved.
- **U04 Cross-provider correspondence.** External IDs, find results and equal
  numbers prove neither uniqueness nor footage equivalence. Reviewed mapping is
  required before any activation.
- **U05 Rights and retention.** The decoder proves no field rights, entitlement
  or current source-content window. Cache freshness is HTTP reuse only and never
  extends a rights grant; expired or terminated content is not revived by a
  hit, restart or clock change.

## Proof artifacts

T01 runs `scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -v ./internal/metadata ./internal/library -run '^TestSeries(NormalizationContract|CatalogueContract)$'`
from the repository root. The bytes that command exercises are:

| Path | SHA-256 |
| --- | --- |
| internal/metadata/series.go | 12efe8c51337fd309b41a1ffd5452102848396f29834aa724603a22bb46bf14c |
| internal/library/series.go | 07ab9cdb6dea6557f13c8bfb3e4a3535ec83adaeb83e20057574252ee86260da |
| internal/library/slotstate.go | da53288553f6b35afc0e4d913180a3b6a19fd702a092714251d683c7bb4e4680 |
| internal/metadata/series_test.go | ed8d895f7d660cbf31894941b2c4cac9d1f07cc7e5d40fe7e4fb9f9619912d15 |
| internal/library/series_test.go | d08520500a04a71731ed9e1235e1a6c70e37b2a9340fea1820ce8571275f4077 |
