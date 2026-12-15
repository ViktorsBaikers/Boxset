# Packaged paths

Your host paths and the container's paths are two spellings of the same
files. Boxset never trusts a spelling: it judges the resolved location on
the filesystem it can see.

- **Mounts.** The data directory must live on a local filesystem. Network
  shares, FUSE and VM-shared folders are refused at startup by filesystem
  type from the kernel mount table — judged at the exact path segment,
  so `/media-evil` is not under a network mount at `/media`, and a local
  mount stacked on a network mount point decides in your favour.
- **Roots.** Library and secret files are opened through rooted handles
  (`os.Root`): a path that escapes its root (`../` spellings, symlink
  hops) is refused, never followed.
- **Credentials.** Key and token files must be owner-only regular files;
  group-readable, symlinked, special or missing files are refused.
- **Identity.** Files are compared by physical identity (`os.SameFile`),
  so the same file reached through a hardlink or a bind mount is one file,
  and a replaced file (new inode) is detected as changed instead of being
  silently trusted.
- **Unrelated files.** Refusals and rechecks never modify neighbouring
  files; bytes and modes outside the judged path are left alone.

When you map host directories into the container, keep the mount points
segment-exact: `/media` on the host mapping to `/media` in the container
is unambiguous; mappings that overlap (`/media` and `/media/local` from
different hosts) make the inner path ambiguous and it will be refused
rather than guessed.
