# Library

The Library shows the titles the household owns or follows, one language at a
time. The server decides the order: it sorts by the stored collation key of the
requested language and then by the canonical title id, so the same page comes
back in the same order on every device.

## Read one poster page

The first call is a plain GET. The language is required; the page defaults to
50 titles and at most 500 are returned.

```sh
curl -sS "http://127.0.0.1:8484/api/v1/library/titles?language=en"
```

```json
{
  "items": [
    {
      "id": 1,
      "metadataId": "tmdb:603",
      "kind": "movie",
      "slotId": 1,
      "revision": 1,
      "monitored": true,
      "profile": "HD-1080p",
      "mediaState": "on_disk",
      "sizeBytes": 1073741824,
      "name": "The Matrix",
      "spine": {
        "marks": [{ "id": "slot:1:0", "state": "on_disk" }],
        "fullCount": 1,
        "omittedCount": 0
      }
    }
  ],
  "total": 1,
  "collectionRevision": 1,
  "changed": false,
  "projectionVersion": 1,
  "queryFingerprint": "…64 hex…",
  "resolvedLanguage": "en"
}
```

A row whose provider name is withheld keeps the name out of the body and sets
`nameUnavailable: true` with a fixed `nameUnavailableReason`. The independent
media state and monitoring value stay present. A withheld identity likewise
sets `metadataUnavailable: true`; an empty string never stands for either.

## Search

`q` searches titles and their visible aliases. The server normalizes it once:
it trims outer Unicode space, applies NFC, lowercases with the Go Unicode
tables, then applies NFC again. It keeps internal spaces, punctuation,
underscores, hyphens, digits and diacritics, and never transliterates or strips
accents. The raw and normalized query must be 1–128 bytes of valid UTF-8
without NUL or U+0001; an empty or invalid value is `query_invalid`.

```sh
curl -sS "http://127.0.0.1:8484/api/v1/library/titles?language=en&q=up"
```

One or two Unicode codepoints after normalization use the indexed exact/prefix
match; three or more are matched literally. Search still returns one
language-ordered keyset page, and its cursor is bound to the same normalized
query.

## Continue

The next page is the server's cursor, passed back unchanged:

```sh
curl -sS "http://127.0.0.1:8484/api/v1/library/titles?language=en&cursor=…"
```

A page bounded by the 128 KiB payload target can report `nextCursor` before
reaching the row limit. Keep reading until `nextCursor` is absent. A cursor is
bound to its language, filter, limit and projection; another one is refused
with `cursor_stale` rather than silently restarting.

## Web consumer

The SPA uses the one factory in `web/src/lib/library/query.ts`:

```ts
import { createInfiniteQuery } from '@tanstack/svelte-query';
import { libraryQueryOptions } from '$lib/library/query';

const list = createInfiniteQuery(() =>
	libraryQueryOptions(scope, { language: 'en', sort: 'title', direction: 'asc' })
);
```

`libraryQueryOptions` binds the scope and normalized query in the key, asks
`api.ts` for the generated request and returns the same `LibraryPage` component.
It never downloads the catalogue: the query is a keyset page, not an all-ids
list.

## Views and display

The same server page renders as Posters (default), Shelf, or Table. Switch
with the View control; the order, total, and loaded pages do not change.
Posters offers Small, Medium, and Large sizes. Density is Comfortable or
Compact. Titles, the monitored word, and the quality profile can each be
shown or hidden.

In Table view, columns can be shown or hidden and reordered with the move
buttons or by dragging a column row. Title is required and stays first in
the list of options; it cannot be hidden or moved. Column choices only
cover fields the page actually returns: title, status, monitored, quality
profile, kind, size, and spine marks. A value the page does not return is
never invented for display.

Titles render in their own language and direction. In Shelf and Table, the
list reports each row's position out of the loaded rows; the header total
always shows the full filtered count from the server.

## Selection actions

A selection resolves its membership on the server once, stores the exact
items, and shows a bounded preview (50 at a time). Execute then acts on
those stored items under your current permissions; the original filter is
never re-run, so an item stays in the selection even if an earlier item's
change moves it out of the live filter. The receipt pages the same stored
items (500 at a time) with each item's outcome.

Create a preview for titles matching a filter, minus any exclusions:

```sh
curl -sS -X POST "http://127.0.0.1:8484/api/v1/library/selections" \
  -H 'Content-Type: application/json' \
  -d '{"requestId":"00000000000000000000000000000001","operation":"monitor","monitored":true,"query":{"language":"en","kind":"movie","filter":"{\"predicates\":[{\"property\":\"monitored\",\"operator\":\"is\",\"value\":false}]}"}}'
```

Read the next preview page with the returned cursor; the same selection,
review revision, operation and digest are bound into it:

```sh
curl -sS "http://127.0.0.1:8484/api/v1/library/selections/<selectionId>/preview?expectedRevision=1&cursor=<nextPreviewCursor>"
```

Execute the reviewed selection with the preview's `payloadDigest`, then
read the receipt the same way (`/receipt`, with `expectedRevision` and
`cursor` together for continuations, or neither for the first page). A
conflict on the receipt read reloads the same receipt; it never creates a
new preview or repeats an effect. Operations with no available action in
this build (refresh, search, rename, tags, minimum availability) can be
previewed but refuse to execute without changing anything.
