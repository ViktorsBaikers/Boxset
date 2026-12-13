# Indexers

Boxset queries Newznab (Usenet) and Torznab (torrent) indexers through the same
configured source. A source keeps its own API and grab allowance, and every
query and grab is charged to that source.

## Configure a source

Add an indexer with a key, name, base URL and API path. The API key is sealed and
only its masked tail is shown again. Test the source before enabling it: a
source cannot start enabled until a Test at its current configuration succeeds.

## Newznab caps and search

A Newznab source is tested against the provider's own caps answer. The Test
reads the advertised server version, page limits, search modes and categories
from that answer; nothing is assumed from the kind alone. A caps answer with
no version or no page limit is an explicit incomplete refusal, and the source
stays untested for that configuration. A mode the provider marked
unavailable is named as unsupported; a mode the answer never mentions stays
unknown, never supported.

A provider that refuses the credential inside an otherwise successful answer
(the credential, privilege and suspended-account codes) is an explicit
authentication refusal. Any other error body, an HTML answer or an unreadable
document is refused as a body error. Neither becomes a successful empty
result, and a refused Test changes nothing about the stored configuration.

Search asks the stored caps about its own mode before sending: when the caps
mark the movie mode unavailable, the query is refused with no provider call.
Otherwise the query runs against the configured origin with the sealed API
key, and the parsed releases are retained as evidence of what the provider
returned. A completed search proves only that the provider answered the
query; it is not proof that a release is eligible or that a grab will
follow. Zero matches is a completed empty result.

## Torznab torrent facts

A Torznab result carries torrent evidence only when the provider reports it:

- seeders and peers, kept as separate facts;
- the infohash, when the provider sends a 40- or 64-character hexadecimal hash;
- the advertised categories as a distinct list, with their provider labels;
- the categories whose provider label names anime;
- the exact minimum ratio in thousandths;
- the minimum seed time in **seconds**, exactly as the wire sent it.

A missing value is unknown, never zero and never a guessed default. A repeated
scalar attribute that disagrees with the first observation is a conflict, not
the last value; repeated categories are a list, deduplicated and bounded. A
magnet is used only when it carries a valid v1 or v2 infohash and stays within
the locator bound; otherwise the torrent link remains the artifact. The settings
form does not set a seed policy, and the source never converts the wire seed
time into configured minutes.

Search support follows the provider's own caps answer. A Torznab text query is
refused when the provider marked its text search unavailable; it does not
inherit Usenet search modes or answer with an empty success.

## BroadcasTheNet

A BroadcasTheNet source is a TV torrent tracker reached by JSON-RPC. The API
key travels in the request body only — never in a URL or a header — and the
provider must have approved this server's source IP before a call is accepted.
Search is free text or the documented TV criteria (TVDB, TVRage, IMDb, hash,
tags, and the Season/Episode category); a TVDB id takes precedence over a
TVRage id. An unsupported filter refuses instead of widening the search.

A limit answer from the provider is a typed refusal: the query stops, nothing
removes or retries it, and the source stays untested for that configuration.
An unreadable or incomplete answer is refused the same way. A multi-page
result that reaches the per-query physical bound keeps the releases already
read and reports the query as partial, never as a completed empty search.
Zero matches is a completed empty result. Provider counts, sizes and times
stay explicit facts; a missing value stays unknown, and a provider `Internal`
origin is provenance text, not a freeleech promise.

## FileList

A FileList source is a torrent tracker reached by its JSON API. The username
and passkey travel only as a Basic credential to the configured origin —
never in a URL, a log or a saved row — and the form never shows them again.
Search currently sends free text; criteria-based search keys are unverified
pending owner capture. An unknown category refuses instead of widening the
search to a generic category.

A refused credential or a limit answer stops the query typed, with no
retry after it. An unreadable answer is refused the same way. One response
is the whole search: there is no paging to follow. A result row without a
size is skipped rather than read as a zero-size release, and a missing
seeder or leecher count stays unknown; peers are reported only when both
counts came back. Zero matches is a completed empty result.

## HDBits

A HDBits source is a torrent tracker reached by its JSON API. The username
and passkey travel only as a Basic credential to the configured origin —
never in a URL, a log or a saved row — and the form never shows them again.
Search sends free text on the production path; the admitted criteria
(series and movie identifiers, categories, codecs and mediums) are bounded
and validated, and their exact wire keys are unverified pending owner
capture. An unknown category refuses instead of widening the search.
Anime season searches are served; an anime episode or a special search
refuses instead of returning an empty result.

A successful HTTP answer whose body reports a failure is still a refusal:
a refused credential stops the query typed with no retry after it, and any
other failed body status is refused the same way. One response is the
whole search: there is no paging to follow. A result row without a size
is skipped rather than read as a zero-size release, and a missing seeder
or peer count stays unknown. Zero matches in a successful body is a
completed empty result.

## PassThePopcorn

A PassThePopcorn source is a movie torrent tracker reached by its JSON API.
The username and passkey travel only as a credential to the configured
origin — never in a URL, a log or a saved row — and the form never shows
them again. Search sends free text on the production path; an IMDb search
is preferred when given, and its exact wire key is unverified pending
owner capture. Series and special searches refuse instead of returning an
empty result.

Only the admitted flag words — golden, approved, freeleech and scene —
are kept as release flags. A configured required-flag list is bounded to
32 of those words and an unknown word refuses instead of being read as a
known flag. An unknown flag word is never treated as a known flag, and
no numeric flag policy is invented. A result row without a size is
skipped rather than read as a zero-size release, and a missing seeder
count stays unknown. Zero matches in a successful body is a
completed empty result. Downloading through this source refuses typed
until its download credential placement is verified.

## TorrentPotato

A TorrentPotato source is a movie torrent source reached by its JSON API.
The username and passkey travel only as a credential to the configured
origin — never in a URL, a log or a saved row — and the form never shows
them again. Search sends the title (plus the year when given), or the IMDb
ID when one is given. Series and special searches refuse instead of
returning an empty result.

Sizes arrive in the producer's own unit, not bytes. The admitted producer
emits binary mebibytes, converting at exactly 1048576 bytes per wire unit,
bound to its source contract digest; the producer truncates sub-mebibyte
remainders, so only the wire value converts. No other unit is admitted:
an unproved unit, an unknown digest, or a unit that does not match its
digest refuses instead of guessing a scale, and a size too large to
convert is refused rather than rounded or read as zero. A negative seeder
count is the producer's unknown marker and stays unknown.
Zero matches in a successful
body is a completed empty result. Downloading through this source refuses
typed until its download credential placement is verified.

## Pull from Prowlarr

A Prowlarr pull is a preview, not a write. Boxset reads the manager's configured
indexers once and shows the reviewed changes: the source name, kind, base URL,
API path and a masked key replacement. Local fields the manager does not own —
enabled state, priority and the API/grab allowances — stay as the stored values.
A configuration change stops an enabled source until a new Test passes.

Apply commits only that reviewed plan through the same configured-source writer.
The manager is read again; if its answer, a local source or the schema changed
after the preview, apply returns a conflict and writes nothing. Preview again
before applying. Repeating an apply whose values already landed reports the
sources as unchanged instead of writing again.

A masked manager key cannot become a local secret. A new source without a usable
key, a non-scalar, unknown or duplicated manager field or an indexer kind this
build does not support is listed as a skip with its reason, never silently
dropped or corrected. Boxset does not discover indexers from Prowlarr and
never pushes local changes back, and a pull never changes category state.

## RSS feeds and delivery

One RSS fetch is shared by every consumer that needs it: Boxset fetches the
feed once, stores the releases, and keeps a delivery record for each consumer
before the feed position advances. Two consumers of the same kind each keep
their own record, so neither loses a release the other processed.

If Boxset stops after storing a feed but before a consumer finishes, the
pending deliveries are retained and resume on the next start without fetching
again. A consumer acknowledges a delivery only after its own result is stored;
an older acknowledgement is refused rather than overwriting the newer state.
The first fetch of a feed establishes its starting position only — it never
claims releases from before that point were covered.

## Selected files and cleanup

A selected download completes when every accepted file has either imported
with verified placement evidence or been skipped with a recorded reason.
Files still downloading do not block the ones that finished, and a file that
was carried into a later selection keeps its original evidence.

Cleanup of the client item is separate from that completion. A download
that arrived without a client item needs no cleanup. A client-backed
completion instead records waiting cleanup work; no client item is removed
until that separate cleanup is accepted, and a cleanup problem never
reopens a completed import.

## When a finished download becomes importable

A completed download is importable only when the client reports it finished
and the finished folder itself checks out: the folder is inside a configured
media root, it holds at least one media file, and nothing in it is still
growing, partial, temporary, a leftover volume or proof file, or a symbolic
link. A download that is still post-processing (extracting, verifying or
moving) waits instead of importing. A failed download imports nothing. When
the evidence is missing or the root changed since it was gathered, the
download waits for fresh evidence rather than guessing. Waiting never
deletes the download; the same finished folder can be picked up again once
its evidence is complete.

## Decypharr download client profile

A Decypharr bridge can be configured as its own qBittorrent profile. The
profile is chosen explicitly when the client is added; Boxset never guesses
it from the version the bridge reports. Testing the client requires the
bridge's exact emulated versions, so a native qBittorrent at the same
address does not pass as a bridge.

The bridge's answers are weaker than a native client's. Adding a download
returns no item identity, so Boxset accepts the add only when the exact
torrent hash shows up in the bridge's list afterwards. If it does not, the
download stays unknown for reconciliation — it is not resent and not
reported as accepted. Pause, resume and recheck exist on the bridge but do
nothing, so Boxset refuses them instead of reporting success. There is no
start-paused or metadata-stop setting for this profile, and completed or
failed downloads are never removed from the bridge automatically: its
delete cannot prove the files stay where they are. Removing them remains a
manual cleanup decision outside Boxset.

An rdt-client bridge can likewise be configured as its own qBittorrent
profile, chosen explicitly and never guessed from the reported versions.
Its add can wait on the backing provider for a long time, so Boxset's own
deadline bounds the wait: if the deadline passes first, the download
stays unknown with its exact hash kept for reconciliation, and the add is
never sent twice. An empty success is accepted only when that hash is
observed in the bridge's list within a small fixed number of checks. A
torrent the provider calls finished is not yet importable: the finished
folder still has to prove itself complete before anything is imported.
Local pause does not stop the provider's metadata work, so Boxset refuses
pause, resume and recheck for this profile, offers no start-paused or
metadata-stop setting, and never removes downloads through the bridge:
its finished-action removal forgets only its own list row and cannot
prove the files stay where they are.

A Decypharr bridge can also be configured as its own SABnzbd profile,
chosen explicitly in the same way; testing it requires the bridge's exact
emulated version, so a native SABnzbd at the same address does not pass as
a bridge. Adding a download is accepted only when the bridge reports
success with no error and returns an item identity; the bridge allocates a
fresh identity for every request, so adding the same NZB twice gives two
separate items. There is no remove-completed or remove-failed setting for
this profile: the bridge's delete always removes the downloaded files, so
it cannot be used to forget a download while keeping its files. Boxset
refuses that removal instead of sending it, and removing the bridge's
downloads remains a manual cleanup decision outside Boxset.

An rdt-client bridge can also be configured as its own SABnzbd profile,
chosen explicitly in the same way; testing it requires the bridge's exact
emulated version and a present success, so a missing or empty answer does
not pass as success. Adding a NZB is only the bridge's local admission:
it returns the identity of the file itself before its backend accepts
anything, so an accepted add does not yet mean the download will run or
finish. The bridge may show a download as completed before anything has
been unpacked or checked, so Boxset does not treat that display as ready
to import. There is no remove-completed or remove-failed setting for
this profile: its finished-action acknowledgement can mean nothing was
removed at all, so it cannot be used to forget a download while keeping
its files. Boxset refuses that removal instead of sending it, and
removing the bridge's downloads remains a manual cleanup decision
outside Boxset.
