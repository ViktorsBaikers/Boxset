# First access and recovery

This page covers the two operator journeys that do not need the API: creating the
first administrator, and getting a stopped installation usable again. Restore, key
import and secret reenter run with the server stopped, take the data directory's
lifetime lock, and print a fixed reason code when an operational refusal stops
them. Usage errors, such as an unknown flag or a missing argument, exit 2
without a reason line. `setup-token` and `healthcheck` do not take the lock.
The state layout and the full refusal table are in `docs/operations.md`.

## First access

The data directory (`BOXSET_DATA_DIR`, default `/config`) holds `boxset.db`, the
lifetime lock, the key files, the setup token and the recovery copies. Start the
server:

```sh closure-example
boxset serve
```

The setup token exists only while no administrator exists. Read it from a terminal;
the command refuses a pipe or any other non-interactive caller, and the token never
appears in the startup log, an API response or a diagnostic:

```sh closure-example
boxset setup-token
```

In a container, Boxset can tell from inside that it is in a container, but it
cannot name its own container. No exact command is shown from inside. On the
host, find the container's actual name or ID in your deployment (for example
its Compose service or `docker ps`), then run the same command with a
terminal attached, substituting that actual name or ID:

```sh
docker exec -it <actual-container-name-or-ID> /boxset setup-token
```

The `-it` terminal attachment is required: `setup-token` refuses a pipe or
any other non-interactive caller.

Open `http://127.0.0.1:8484/setup` and enter the token with the first
administrator's name and password. A deployment that cannot read a terminal may set
`BOXSET_SETUP_TOKEN` (at least 16 characters) in its template; it is consumed once
and ignored after the first administrator exists. The setup route closes atomically
once an administrator exists and answers `setup_completed` after that. Creating
the first administrator consumes the setup verifier in the database, so the
token stops working even though its owner-only file may remain in the data
directory. A closed installation never rewrites or re-arms that file on
restart, and printing it again cannot reopen setup.

On Unraid (`deploy/unraid/boxset.xml`) and TrueNAS
(`deploy/truenas/boxset.yaml`) the `BOXSET_SETUP_TOKEN` field is optional and
ships empty. Leave it empty and retrieve the generated token with a terminal
attached, substituting the actual container name from your deployment:

```sh
docker exec -it <actual-container-name-or-ID> /boxset setup-token
```

Or set your own token of at least 16 characters in the template field before
the first start and use that value at `/setup`. Either way the verifier is
consumed exactly once: replaying the token, or restarting a closed
installation with the same or a new value in the field, cannot create another
administrator and never rewrites the token file. Clear the field after the
first administrator exists; the token never appears in the startup log, an API
response, or a child process environment.

Confirm the service reports a usable state:

```sh closure-example
boxset healthcheck
```

`ready` exits 0. Every other state exits 1 and names the state; an unreadable run
record exits 3 `healthcheck_unavailable`. The container health check uses this
command, not a log line.

Sign in at `http://127.0.0.1:8484/sign-in`. The session cookie is `HttpOnly`,
`SameSite=Lax`, and `__Host-` when served over TLS. A local-bypass or
no-auth-for-local-addresses deployment still rejects a request with an unknown
`Host` header.

## Restore a snapshot

Stop the server before any stopped command. The minimum recovery path is one
restore of a snapshot this binary accepts:

```sh closure-example
boxset restore --from "$BOXSET_SNAPSHOT"
```

In the Compose deployment the same operation is:

```sh
docker stop boxset
docker run --rm -it -v boxset_config:/config -v /host/backup.db:/snapshot.db:ro <image> /boxset restore --from /snapshot.db
docker start boxset
```

On success it prints `restored epoch=<N> recovery=<path>`. Keep that path: it is
the previous state and the only way back is a second `restore --from` of it.
Nothing is changed when the command refuses:

| Reason | Exit | Meaning |
| --- | --- | --- |
| `lock_held` | 3 | a server or another stopped command uses the directory |
| `restore_in_progress` | 3 | a journal from an unfinished restore is present |
| `restore_unsupported` | 3 | this platform cannot make a restore durable (Windows) |
| `snapshot_invalid` | 2 | the file is not a database this binary can restore |
| `snapshot_newer` | 2 | a newer Boxset wrote it; use that version |
| `installation_mismatch` | 2 | the snapshot belongs to another installation |
| `authorization_state_unavailable` | 2 | the current database has no identity or access state to restore over |

The restore copies the current database with `VACUUM INTO`, removes the stale log
of the file it is about to replace, applies the snapshot, and then applies the
current installation's accounts over it by id. A name, verifier, role or disable
that the installation holds now wins; an account created after the snapshot is
kept; an account only the snapshot has is disabled. `setup` never reopens.
`restore_epoch` rises above both sides, so every session and API key from before
the restore is denied; browser users sign in again and integrations need new keys.
Separately encrypted provider credentials keep their keys. An interrupted restore
resumes at the next start: before the replacement the staged copy and journal are
discarded, after it the reconciliation is repeated before anything is ready.

## Profiles and current authority

The three seeded quality profiles (`any`, `HD-1080p` and `HD-720p/SD`) are
library policy, not credentials. An edit to their quality order, cutoff or size
bounds survives a restart and a restore of the same installation. A profile is
identified for durable ownership by the installation and the account or the
local-bypass partition, never by the current session or key.

That ownership is not permission. Every read and edit still runs its current
role and credential scope, the credential's own revision and the current
restore epoch. Changing a password, rotating a key or reconciling a changed
bypass configuration does not create a new owner, but it can end the credential
that could use the profile. A restore keeps the profile rows and their owner,
and it still requires a fresh sign-in before the profile can be read or edited.

## Recover a lost key

`key_missing` or `key_mismatch` means a record names a key file that is absent or
does not hold the bytes its name promises. Put the right 32-byte file back:

```sh closure-example
boxset key import "$BOXSET_KEY_FILE"
```

The command publishes the bytes at `keys/<key_id>.key` only when the installation
already records that fingerprint, and never rewrites a file already there. A
fingerprint no record names exits 2 `key_unknown`; differing bytes at the path exit
2 `key_unsafe` and the operator moves the file aside, because Boxset never does.
Then start the server again and confirm `ready`.

A record whose plaintext can be supplied by its owner is re-entered from a file only
that owner can read (mode 0600, 1 byte to 1 MiB):

```sh closure-example
boxset secret reenter --id "$BOXSET_SECRET_ID" --from "$BOXSET_SECRET_FILE"
```

The supplied bytes never appear in a command line, an output or a log. Version N+1
becomes current and every earlier version keeps its key, nonce and ciphertext.
`session`, `api_key` and `restore_epoch` are untouched, so old credentials stay
denied. A platform barrier that cannot complete exits 1
`key_sync_failed stage=<file|dir|metadata>`: nothing references the key until a
retry completes it.

## What these journeys do not prove

- A clean stop, a terminated process or a restart is application-crash recovery. It
  is not a power-loss proof; hardware and filesystem flush behaviour is separate
  evidence (ADR 0003, `docs/portability.md`).
- Windows has no durable restore barrier: `boxset restore` and a start that finds a
  journal exit 3 `restore_unsupported` before anything is created or changed. Key
  import and secret reenter are available there with the file-flush barrier
  described in `docs/portability.md`; their Windows runtime is compiled-only and
  not claimed as run.
- A synthetic snapshot and synthetic accounts exercise the commands, not a
  particular real library's contents.
