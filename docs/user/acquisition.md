# Indexers

Boxset queries Newznab (Usenet) and Torznab (torrent) indexers through the same
configured source. A source keeps its own API and grab allowance, and every
query and grab is charged to that source.

## Configure a source

Add an indexer with a key, name, base URL and API path. The API key is sealed and
only its masked tail is shown again. Test the source before enabling it: a
source cannot start enabled until a Test at its current configuration succeeds.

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
