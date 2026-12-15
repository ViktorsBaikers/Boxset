# Container drain

Stopping Boxset is a drain, not a kill. The application bound is
**thirty seconds**; give the container **at least forty seconds** of
grace so the drain finishes before any forced termination:

    docker run -d --stop-timeout 40 …   # or compose: stop_grace_period: 40s
    docker stop -t 40 boxset            # -t is the grace on stop

## What a stop does, in order

1. New claims and mutations stop, and the stream layer publishes the
   draining state and closes every open stream.
2. Requests finish or are cancelled; the metadata worker must join.
3. Outbound flights and pinned clients close before the jobs runtime
   stops (claims stop, live attempts are cancelled and joined).
4. The artifact spool closes, then the store closes.
5. Only then is the data-directory lifetime lock released — the lock
   is the last step of every stop.

Exit code 0 means the whole sequence finished. A lock released early,
or a store closed under a live attempt, would be a false success; a
stop stops new effects instead and reports the refusal.

## When work cannot join

If the mutation-capable worker cannot join in time, or a managed
child tree's completion is unknown (leader gone but descendants
unproven), the stop keeps the fence and the lock. Leadership exit
alone never proves quiescence. The process must exit before another
start takes the directory; the lock is released by the operating
system at exit, never by an early unlock.

## Restart

Work accepted before the stop survives it. Required intent stays in
the store across a forced termination and a restart, and the next
start reconciles it — an unknown outcome is reconciled before any
new attempt, never blindly retried. Restarting on the same config
volume is the supported path; the data directory must stay on a
local filesystem (see [Container image](container-image.md)).

Forced termination after the grace (`SIGKILL`, host power loss) loses
no accepted work, but may leave an attempt mid-flight: the next
start's reconciliation owns that recovery, and no second start may
take the lock while the first can still mutate.
