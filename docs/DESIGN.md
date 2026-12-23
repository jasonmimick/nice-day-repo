# Design: Nice Day Repo

## Problem

Coding agents create git worktrees, branches, temp folders and scratch files, and
often exit without removing them. One developer loses some disk space. A software
factory running 100-1,000 agents fills disks, slows down git, and leaves nobody sure
which leftovers still matter.

The difficult part is not deleting files. It is knowing that a file is abandoned, and
recovering when that judgement is wrong.

## Options

1. **Cron job with `rm -rf` and `git worktree prune`.** Simple. It cannot tell
   abandoned work from unfinished work, and there is no undo.
2. **Central service that inspects and deletes over SSH or an API.** One place to
   manage, but it needs broad credentials on every host, and a compromise of the
   service is a compromise of every host.
3. **A small program on each host that decides locally, plus a central service for
   policy and reporting.** Each host does its own work, so the service stays light.

**Chosen: 3.** The tradeoff is a binary to install on every host.

## Lifecycle

| Step | Effect | Reversible |
|---|---|---|
| scan | Read-only classification | - |
| tow | Moves the item into the impound lot | yes, `release` |
| crush | Deletes lot entries past the holding period | no |

Disk space is freed at crush, not at tow.

### Disk limit

A machine that runs agents unattended can fill its disk in less than the holding
period. With a disk limit (`--disk-limit 75`, or `disk_limit_percent` in the config),
crush also deletes held items before the holding period ends: oldest first, one at a
time, measuring the disk before each, and stopping once it is at or under the limit.
An item held for less than 1 day is never deleted this way. The limit is measured on
the filesystem that holds the lot, because that is where a crush frees space.

The tradeoff is a shorter undo window on a full disk: at worst 1 day instead of 7. The
limit is local to each machine. The fleet server cannot set it, for the same reason it
cannot set paths.

## Verdicts

- **tow**: idle, and nothing would be lost that is not in git or easily regenerated
- **review**: idle, but a person should look. Never towed automatically.
- **keep**: in use or recent

| Kind | Towed when | Sent to review when |
|---|---|---|
| worktree | idle and clean; its branch stays in the repo | uncommitted changes, rebase or merge in progress, commits on no branch, ignored files that are not known build output (such as `.env`) |
| ghost (registered worktree whose folder is gone) | past the idle time | its commits are on no branch |
| branch | matches an agent pattern, merged into the default branch, idle | never; unmerged branches are kept |
| temp | matches an agent temp pattern, idle, owned by this user | contains a git checkout or a socket |
| junk | untracked, not ignored, matches a junk pattern, idle | - |

Always kept: main checkouts, locked worktrees, anything containing a `.niceday-keep`
file, and anything that is the working directory of a running process. Each item is
checked again immediately before it is moved.

## Fleet

Each node fetches policy, scans, optionally tows, and posts a summary.

- The server can set only the mode, idle times and holding period. Scan roots and
  file patterns are local to the node, so a compromised server cannot point nodes at
  other paths.
- A node tows on the server's instruction only if it was started with `--allow-tow`.
- Nodes enforce a minimum idle time of 1 hour and a minimum holding period of 1 day.
- If the server is unreachable, the node only observes.
- Nodes add random delay to their interval so they do not all report at once.

## Testing

Tests use real git repositories in temp folders: one for each verdict, a tow and
release round trip, and 1,000 nodes reporting to one server.

## Production limits

- One server process, with state in JSON files. High availability needs Postgres.
- One shared token. Per-node credentials and SSO are not built.
- Serves HTTP; put it behind a TLS proxy.
- Squash-merged branches are not detected as merged, so they are kept.
- Remote branches and pull requests are not cleaned up.
- macOS and Linux only.

## Open questions

- Should remote branch cleanup be a GitHub App?
- Should agents register ownership when they start, so that abandonment is known
  instead of inferred from idle time?
