# Parity matrix

This file carries two inventories: the foundation dispositions for the affected
backend (`B`) and frontend (`F`) parity rows, and the parser fixture inventory.
Section numbers name `docs/reference/parity-backend.md` and
`docs/reference/parity-frontend.md`; a later owner is one milestone of the
recorded sequence, never a vague "later".

Legend: `implemented` means the foundation delivers the accepted behaviour for the
row; `improved` means the redesign is in place and the named later milestone owns
the rest; `reasoned non-goal` means the row is deliberately not ported and the
evidence names the accepted decision. Every row also names a repository evidence
path. `none` is used only for a reasoned non-goal, where no later milestone
inherits the row.

## Backend dispositions (B §1, §2, §10, §12, §13)

| Ref | Affected source row | Disposition | Later owner | Evidence |
| --- | --- | --- | --- | --- |
| B§1.1 | .NET solution layout of 28 Sonarr and 25 Radarr projects | implemented | M00a | go.mod |
| B§1.1 | Windows tray app, service helpers, updater and firewall COM interop | reasoned non-goal | none | docs/adr/0001-foundation-decisions.md#D-01 |
| B§1.1 | Sonarr Api.V5 surface is deferred after 1.0; the native /api/v1 contract is current | improved | M11 | docs/adr/0001-foundation-decisions.md#D-16 |
| B§1.1 | NzbDrone.SignalR hub pushes resource-change messages | improved | M11 | internal/events/hub.go |
| B§1.1 | A checked-in OpenAPI document per API version | implemented | M00a | internal/api/openapi.json |
| B§1.1 | NzbDrone.Integration.Test and Automation.Test end-to-end suites | improved | M17 | cmd/boxset/serve_integration_test.go |
| B§1.2 | NzbDrone.Core holds all domain logic, persistence and integrations | improved | M01a | internal/library/identity.go |
| B§1.2 | Parser and DecisionEngine folders hold release-name and quality logic | improved | M04 | internal/parse/regex.go |
| B§2.1 | Every persisted entity has an integer Id; navigations are not columns | implemented | M00a | internal/store/migrations/00001_library.sql |
| B§2.1 | Series metadata and user state live in one row | improved | M02 | internal/store/migrations/00001_library.sql |
| B§2.1 | Movie identity, library membership and per-slot user state are separate rows | improved | M05 | internal/store/migrations/00001_library.sql |
| B§2.2 | Real foreign keys and cascades replace orphan-cleanup housekeepers | implemented | M00a | internal/store/migrations/00001_library.sql |
| B§2.3 | Series types, anime and alternate episode numbering | improved | M03 | internal/store/migrations/00001_library.sql |
| B§2.4 | Relations upstream stores as JSON are normalised into tables where implemented | improved | M05 | internal/store/migrations/00001_library.sql |
| B§2.4 | STRICT tables and composite ownership keys replace the loose schema | implemented | M00a | internal/store/migrations/00001_library.sql |
| B§10.1 | Separate OpenAPI documents per API version | improved | M11 | internal/api/openapi.json |
| B§10.2 | Shared base controllers, error mapping and current-credential auth | implemented | M00a | internal/api/api.go |
| B§10.2 | Provider-settings client schema builds forms from backend field metadata | improved | M10 | docs/adr/0001-foundation-decisions.md#D-08 |
| B§10.3 | Versioned route tables for `/api/v3` and `/api/v5`; v5 is deferred after 1.0 | improved | M11 | docs/adr/0001-foundation-decisions.md#D-16 |
| B§10.6 | Forms/basic/API-key auth, CSP, compression and validators | improved | M17 | internal/server/compress.go |
| B§10.6 | Weak ETags and collection-revision validators | improved | M01a | internal/api/users.go |
| B§10.6 | The shell is mounted under a per-installation URL base | implemented | M00a | internal/server/base.go |
| B§10.6 | Compatibility virtual instances mount each under its own URL base | improved | M11 | docs/adr/0001-foundation-decisions.md#D-16 |
| B§10.7 | SignalR hub with resource-change message names | improved | M11 | internal/events/stream.go |
| B§12.1 | One Series row mixes user state and metadata; movie metadata is separate | improved | M02 | internal/store/migrations/00001_library.sql |
| B§12.1 | File granularity: one episode file may cover several episodes | improved | M02 | internal/store/migrations/00001_library.sql |
| B§12.1 | Hierarchical monitoring for TV and flat monitoring for movies | improved | M02 | internal/store/migrations/00001_library.sql |
| B§12.2 | Metadata through project-operated proxies (SkyHook, api.radarr.video) | reasoned non-goal | none | docs/adr/0001-foundation-decisions.md#D-14 |
| B§12.3 | Stable string codes replace the colliding app-specific integer enums | improved | M11 | internal/parse/vocab.go |
| B§13.1 | Provider framework with settings schema, test-before-save and masked secrets | improved | M10 | internal/secret/secret.go |
| B§13.1 | Typed event bus publishes after commit to sync and async handlers | improved | M01a | internal/events/hub.go |
| B§13.1 | Persisted command queue with lanes, priority and orphan recovery | improved | M01a | internal/jobs/jobs.go |
| B§13.1 | Backup and restore of database plus configuration | improved | M15 | docs/operations.md |
| B§13.2 | Real foreign keys with cascades replace orphan housekeepers | implemented | M00a | internal/store/migrations/00001_library.sql |
| B§13.2 | Parser depends on .NET-only regex features | improved | M04 | internal/parse/regex.go |
| B§13.2 | SignalR replaced with SSE carrying the same messages | improved | M11 | internal/events/hub.go |
| B§13.2 | Platform shims replaced with Go-native service management | improved | M15 | docs/portability.md |
| B§13.3 | Upstream parser test corpora reused under GPL-3.0 | improved | M04 | internal/parse/corpus/corpus.go |

## Frontend dispositions (F §1)

| Ref | Affected source row | Disposition | Later owner | Evidence |
| --- | --- | --- | --- | --- |
| F§1.1 | React 18, Vite/webpack, react-router, redux/zustand and react-window | improved | M00b | web/package.json |
| F§1.1 | TanStack Query server-state hooks | improved | M01a | web/package.json |
| F§1.1 | Icons, fonts, drag-and-drop and component libraries | improved | M00b | web/package.json |
| F§1.3 | Redux tree, react-query caches and persisted option stores | improved | M01a | web/src/lib/api.ts |
| F§1.4 | SignalR reconnect/backoff and message-name handlers | improved | M11 | web/src/lib/events/client.ts |
| F§1.5 | Server-side localization dictionaries and 45 locale files | improved | M14 | web/messages/en.json |
| F§1.6 | Boot sequence gates the shell on whole-library, command and status fetches | improved | M00b | web/src/routes/+layout.svelte |
| F§1.6 | Authentication is a dedicated sign-in route, not an undismissable modal | improved | M00b | web/src/routes/sign-in/+page.svelte |

The foundation shell delivers the Svelte/Vite/adapter-static stack, the native
`/api/v1` client and its generated types, the setup and sign-in routes, one English
Paraglide catalogue and the SSE client. It does not silently claim React-era
screens, locale coverage, library state management or the compatibility API; those
belong to the owners above.

## Full-inventory reconciliation: planning checkpoint

The foundation rows above are not an exhaustive disposition of either inventory.
Physical registration is complete for the backend source, but exact native
member, version, owner, redesign and behavioral-proof qualification remains
partial. Registration counts are not feature counts or delivered parity.
No additional provider, behavior, source opening or reasoned non-goal is
authorized by this checkpoint.

| Population | Finite source/account | Current qualification |
| --- | --- | --- |
| Backend, all 6,649 source lines | 4,797 substantive/pointer records plus 1,852 structural lines; ten disjoint registers `backend-leaves-01-20261103.yaml` through `backend-leaves-10-20261103.yaml` | Root independently checked bounds, duplicates, overlap and complete line accounting in `backend-registration-accounting-20261103.json`. This is not semantic parity or runtime proof. |
| Backend owner/member bindings | `backend-owner-binding-low-01.full.return.yaml`; `backend-owner-binding-high-01.normalized.yaml` | Actual accepted-owner and proposed-member/proof associations remain leaf-specific. Every original unresolved constituent, implementation observation and cross-reference remains attached. Raw high return and exact duplicate-key normalization remain preserved. |
| Frontend explicit inventory | `parity-frontend-audit-01.partial.yaml`: 61 subsections, 20 recorded bugs, 13 differences and 52 screen mappings | Existing explicit row/leaf identities remain finite; overlapping provider-field occurrences do not establish a unique field denominator. Unnamed fields, options and token variants are not fabricated. |
| Frontend owner/member bindings | `frontend-owner-binding-low-01.normalized.yaml`; `frontend-owner-binding-high-01.normalized.yaml` | Unmatched explicit leaves remain individually unresolved, not covered by a family name or generic schema. Exact raw returns and transport normalization records remain preserved. |

All filenames in this section resolve beneath
`.devrites/work/boxset-m16-parity/references/`. Proposed declarations and planned
asserting tests are not current exports, admitted provider support, executed
proof or an approved replacement. Existing fields and behaviors must receive
their exact accepted native equivalent, actual source/version/proof binding,
or an already-authorized reasoned non-goal before dependent approval. Historic
bugs and implementation mechanisms are not automatically new native options.
Original owners retain their producer boundaries; a later consumer cannot
supply missing producer semantics by projection alone.

Current residual member repairs are inert. M16's complete retained seven-family
sequence and first usable C02 Deluge contour are recorded in
`.devrites/work/boxset-m16-parity/strategy.md` §2;55 delivery identities plus
U01/S01–S04 accounting are not60 implementations. Current reader/writer seams,
source coverage and absent provider/tag implementations are distinguished in
`references/resume861-parity-map.original.return.yaml` under that workspace.
Exact versions,upstream declarations/checkpoints,seven core planning artifacts,
new continuation admissions and full behavioral proof remain separately gated.
No delivery,opening,source or execution approval follows from this planning map.


# Parser fixture inventory

Local records for the native series and movie release-name parsers. The inventory covers the quality entry point and the
title entry points of both sides, as held by the frozen fixtures `testdata/parser/series.jsonl` and
`testdata/parser/movie.jsonl` (schema 2, see `docs/spikes/s1-parser.md`). A row is evidence of an observed comparison, not a
claim of completeness beyond the named entry point.

Legend: every fixture case is asserted; disposed = a mismatch with an answered owner disposition. A fixture holds only
asserted cases, grouped by `scope` (`quality` or `title`) and `scopeOwner` (the entry point the case runs).
`TestCorpusFull` locks the per-scope and per-owner counts and the SHA-256 of both files.

## Quality (`QualityParser.ParseQuality`)

| App | Cases | Passed | Disposed | Inputs parsed |
| --- | --- | --- | --- | --- |
| Series | 356 | 356 | 0 | 398 |
| Movie | 323 | 323 | 0 | 365 |

Inputs parsed exceed cases because the rows for other-source names run four separator variants each, all lowered into one
case with four recorded inputs.

Asserted properties covered: `Quality`, `Quality.Source`, `Quality.Resolution`, `Quality.Modifier`, `Revision.Version`,
`Revision.Real`, `Revision.IsRepack`, `SourceDetectionSource`, `ResolutionDetectionSource`; the consumer rejects any other
property path or an enum member without an explicit code mapping.

## Movie title (`Parser.ParseMovieTitle`, `ReleaseGroupParser.ParseReleaseGroup`, `LanguageParser.ParseLanguages`)

Scope `title` of `movie.jsonl`: the `ParseTitle` movie branch and the release group and language parsers it runs under the
same budget. Every row is a case with recorded arguments, inputs and every asserted property; all cases pass and none is
disposed.

| Entry point | Cases | Passed | Disposed |
| --- | --- | --- | --- |
| `Parser.ParseMovieTitle` (file names through `ParseTitle`; the 126 `$isDir` cases through public `ParseDirTitle`) | 321 | 321 | 0 |
| `ReleaseGroupParser.ParseReleaseGroup` | 161 | 161 | 0 |
| `LanguageParser.ParseLanguages` | 30 | 30 | 0 |
| `Parser.CleanMovieTitle` (production method; the accent case) | 1 | 1 | 0 |

Asserted properties covered: `PrimaryMovieTitle`, `MovieTitle.CleanMovieTitle` (the parsed primary title after
`CleanMovieTitle`, recorded with the expected title before normalization: both sides are normalized), `MovieTitles.Count`,
`MovieTitles[n]`, `ReleaseGroup`, `Year`, `Edition`, `HardcodedSubs`, `ImdbId`, `TmdbId`, `Languages.Count`,
`Languages.First()`, `Languages.Contain` (a membership assertion, recorded under the path plus `.Contain` as the ordered list
of members), and the reserved keys `$result` (the assertion on the entry point's own result: `null` for a rejected name, the
group text of `ParseReleaseGroup`) and `$isDir` (marks a folder-name case, recorded only when true; the consumer calls public `ParseDirTitle`).
The language entry point asserts `$result.Contain` and `First().Id`. The consumer maps language members through the explicit
code table of `vocab.go`, compares a null string with the empty text, and rejects any other property path, entry point or
enum member.

Generated hashed names (a SHA-256 chain and random 32- and 40-character names) have no recordable input; the hostile tests
(`TestHostileMovieTitleRejectsGeneratedHashNames`, `TestHostileSeriesTitleRejectsGeneratedHashNames`) run the same generators
(100 chained hashes, 2 x 500 random names) against `ParseTitle`.

## Series title (`Parser.ParseTitle`, `ReleaseGroupParser.ParseReleaseGroup`, `LanguageParser.ParseLanguages`)

Scope `title` of `series.jsonl`: the `ParseTitle` series branch (with the `ParseSeriesName` and `CleanSeriesTitle` helpers)
and the release group and language parsers it runs under the same budget. 1166 title cases ran:

| Entry point | Cases | Passed | Disposed |
| --- | --- | --- | --- |
| `Parser.ParseTitle` | 754 | 754 | 0 |
| `Parser.ParseSeriesName` | 33 | 33 | 0 |
| `Parser.CleanSeriesTitle` | 44 | 44 | 0 |
| `ReleaseGroupParser.ParseReleaseGroup` | 166 | 166 | 0 |
| `LanguageParser.ParseLanguages` | 169 | 169 | 0 |

`TestCorpusCoverage` asserts every case of both fixtures ran. The `CleanSeriesTitle` cases include `Ríkið` (expected
`rikid`). The series fixtures name the Brazilian member `PortugueseBrazil`; it maps to `portuguese-br`. The fixtures hold the
release group `Neutral` wherever a group name would name an upstream product (one documented substitution, kept in every
recorded input and expected string); a `CleanSeriesTitle` expectation that carries it is compared lower-cased.

## Movie-title decisions

| Topic | Decision |
| --- | --- |
| Null results | `ParseTitle` returns `title_unrecognized` where a name has no title (a name with no letter or digit, a password/yenc name, a hashed release, no matching pattern); a missing string field is the empty string. |
| Directory form | `ParseTitle` is the file form and has no `isDir` argument. The 126 folder-name fixture cases (`$isDir`, including `movie:0403`) pass through public `ParseDirTitle`, which also tries the year-first folder pattern. `ParseTitle` still refuses a year-first name (`TestMovieCorpusDirectoryCasesUseThePublicDirectoryEntry`). |
| Reversed names | A name containing the reversed-title marker is converted so that the interpolated character array formats as its type name: the title becomes that text plus the untouched tail. |
| File extension helper | A trailing dot plus two to four letters or digits is removed only when it is a media extension of the movie quality table (or `.par2`/`.nzb`); the fixture cases that carry `.mkv`, `.mp4`, `.avi` and similar extensions pass, but no case pins the `.par2`/`.nzb` members or an extension outside the table. |
| Language members | `vocab.go` maps every language member, including those the parser never produces, to a code. |
| Accent removal | `CleanMovieTitle` ends in accent removal, and the standard library has no Unicode normalization. The parser implements `CleanMovieTitle` (normalization pattern, lower-casing, umlaut spelling) and accent removal as the standard-library equivalent of decompose, drop non-spacing marks, recompose: a table of the lower-case Latin-1 Supplement and Latin Extended-A letters that have a canonical decomposition, plus removal of combining marks of already decomposed text. Letters without a decomposition (ø, æ, œ, ł, đ and the like) are deliberately absent, with one exception: ð folds to d, because a series fixture asserts that `Ríkið` cleans to `rikid` (`CleanSeriesTitle` shares the table). Any other non-ASCII letter (Cyrillic, Vietnamese, Latin Extended-B) is a hard error, never a wrongly folded string, because it might carry a decomposition the table does not know. The 15 URL title cases are ASCII and the accent case (`Carnivàle`, precomposed) folds to `carnivale`; both run as title cases. |
| String indexes | The title group's index is converted to UTF-16 code units for the simple-release-title replacement; a range outside the string is reported as no result. |
| Long names | A 4096-byte name whose bulk is a trailing word parses (18 ms in the dev image). A name whose title, or whose German tag, is thousands of characters long exceeds the 50 ms match timeout in the unanchored bracketed-alternative and German-remux patterns and fails closed with `match_timeout`; it never returns a partial result. |

## Dispositions

`testdata/parser/dispositions.json` (format version 1, independent of the fixture schema) holds none: no case differs. A
future disposition must bind the case identity, the exact expectation and observed native value, a rationale and an answered
owner question; it must bind every distinct mismatching input observation of the case, so a second input that differs with
another observed value is not covered by the first; a stale or ownerless record fails the quality and title corpus tests.
The consumers reconcile the whole inventory (both scopes) against the per-scope case counts separately from the selected
scope, so a title case cannot be counted as quality and a quality name cannot stand in for a title case.

## Population accounting

`testdata/parser/populations.json` accounts the locked fixture population: per application the file SHA-256, the case and
input counts, and for every scope owner its adapter, its cases, its inputs and how often each asserted key occurs. A title
case is labelled with its own asserted title expectation (`SeriesTitle`, `SeriesTitleInfo.Title`,
`SeriesName.CleanSeriesTitle`, `PrimaryMovieTitle`, `MovieTitles[0]`, `MovieTitle.CleanMovieTitle` or the clean-title
`$result`), never with the release name it was parsed from; the distinct and overlapping label counts are observations of
those labels, not a canonical unique-title count. `internal/parse/corpus/population_test.go` recomputes every number from the
committed fixtures, runs the public adapter of every case it can call on every input, and reports a dropped asserted key,
an adapter that is not bound to its owner, a case credited twice, a relabelled scope and labels taken from file names. The
`ReleaseGroupParser.ParseReleaseGroup` and `LanguageParser.ParseLanguages` cases run no adapter here: their sub-parsers
are not public, and `internal/parse`'s own corpus consumers account every one of them.

The accepted approximately 2700 cases and 1504 unique titles are recorded in the same file as explicitly unresolved
populations with their reasons, together with the loose, strict, plain, generated/self-parse/mock and anime populations
named in the retained plan. No external checkout is admitted, so none of them is reconciled with the locked 2358 cases by
arithmetic, subtraction or a relabelled scope.

## Quality and title decisions

| Topic | Decision |
| --- | --- |
| Movie TELESYNC resolution | The result carries the release's parsed resolution. |
| Version digit that does not parse as an integer (non-ASCII decimal digit matched by `\d`) | The parse returns `title_unrecognized` with no value. |
| Platform path semantics | Linux: only NUL is invalid in a path, only `/` separates when a file extension is read. |
| `Quality` shape | `Source`, `Resolution`, `Modifier` are exposed in addition to `Code` and the detections because the movie fixtures assert them. |
