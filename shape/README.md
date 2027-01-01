# shape

This directory is where an agent building the next app finds the suite's conventions: the shapes every service shares, so that one learned is all learned. Each entry gives the rule, the wire shape once, the shared code with the appkit design page that is its contract, and the precedent app; it cites contracts and never restates a requirement. A sub-project design that departs from an entry records the departure and why.

## Listing

**Rule.** A tool or page that lists data an agent or a person can add pages it, with one shape. A list that configuration bounds (providers, services, subscribers, a thread's labels) is listed whole.

**Wire shape.** The input takes an optional `page`, an opaque string, and an optional `limit`, an integer from 1 to 500, 25 when absent. The answer is the collection member (`widgets`, `runs`, ...) then `next`, an opaque string present exactly when at least one entry follows. An absent or empty `page` is the first page, and `next` is handed back as `page` unchanged. A `page` the tool did not issue, or a `limit` out of range, is refused before the store is read, each with its shared sentence. The token is a keyset position, the sort key of the last entry, never an offset. The members are declared on each tool's own input struct with the shared descriptions; nothing is embedded. `cursor` and page numbers are not used. A page that lists navigates the same window: it takes the tool's `page` token as `?page=<token>` on its own URL (25 entries, no `limit`), answers a token it cannot decode, one issued for a different list included, with 404 and the app's existing not-found page (a URL carrying a token the page never issued names no page; the tools' own refusal sentence stays the agents' interface), and below the list draws a `nav.paging` with First, always, Prev, on any window but the first, Next, when more follow, and Last, always; Prev carries in the same `page` parameter a token the page issues under the tool's name with `-before` appended, naming the 25 entries before the window's first, and a before-token with 25 or fewer entries before it answers a 303 redirect to the first window; Last is `?page=last`, the literal word, naming the last 25 entries, and on a list of 25 or fewer entries it answers the same redirect; `design/README.md` has the markup, the template data and the two-list form.

**Shared code.** `appkit/paging`: `Token`, `Window`, `DefaultLimit`, `MaxLimit`, `BadPage`, `BadLimit`, `PageDescription`, `LimitDescription`, `NextDescription`. Contract: `appkit/specs/design/D25-paging.md`.

**Precedent.** `dummy`: `list_widgets` and the widgets page. Provider-backed lists (`gdrive`, `gmail` search) pass the provider's own token through `page` and `next` and map `limit` onto the provider's page size; their designs say so.

## Storage

**Rule.** A big list is filtered, ordered and windowed by the database: the query carries `WHERE`, `ORDER BY` and `LIMIT`, an index backs the order, and the service never holds more than one page plus one row.

**Wire shape.** None of its own; this is how Listing is served. The keyset condition compares a multi-column key as a row value, such as `(started, id) < (?, ?)`. The usual keys: catalogs by name or slug within the owner; runs and transfers by `started` descending then `id` descending; artifacts by path; log records by sequence, or by time then id.

**Shared code.** `appkit/db` for the open path and `appkit/paging` for the token. Contract: `appkit/specs/design/D25-paging.md`, and the app's own design, which names each list's key.

**Precedent.** `dummy`: a SQL window keyed by `seq`.

## Backup

**Rule.** Every database is backed up. A service keeps its one SQLite database under `state/` and declares it in its manifest, and that declaration is what has it replicated: a database no manifest declares is not backed up, and nothing says so. No database is left out as small, quiet or easy to rebuild. What can be lost goes in `cache/`, which is never backed up.

**Wire shape.** In `etc/manifest.toml`, a `[database]` table with `engine = "sqlite"` and `path = "state/<service>.db"`.

**Shared code.** None; `opsctl` generates litestream's configuration from the manifests. Contract: `opsctl/specs/design/D11-backup-model.md`. What is kept, for how long and who deletes it: `opsctl/AGENTS.md`, Backups on a host.

**Precedent.** `dummy`. `mcp` has no database and declares none.

## Bounded work

**Rule.** Disk and time are the resources that may grow with the data; memory and CPU may not. A service's work over large data may take disk and wall time proportional to the data, and nothing else: its memory is bounded by a page, and each page's CPU is bounded by the page, with no step whose work grows with the whole set, such as comparing a batch against the whole database. The total work is the pages in sequence, which is time. A page is a bounded number of rows, its size a named constant such as `BatchSize`, read by a key cursor with a limit as its own query and written in its own transaction; the service iterates pages until none remain. No statement, transaction or open cursor spans the set, so the problem is not pushed into the database either. Within a page it folds each row into its answer as it reads it and keeps the newest result of a kind rather than every result; it never materializes a whole table, a whole run or every id in memory. A read bounded by one key, such as one record's own rows, is one query and says what bounds it.

Bytes are bounded the same way. A file, an archive, an upload, a download, a database copy or a process's output is a stream, never a value: it moves through fixed copy buffers from where it is to where it goes, and nothing between the two ends holds the whole or waits for it. There is no `io.ReadAll`, no `bytes.Buffer` or slice that grows with the data, and no process output captured whole unless what the process prints is bounded by its arguments. Where the whole must exist before it is used, such as an archive checked before anything it replaces is touched, that somewhere is disk, never memory. What a program holds at once is named in its design, and each bound is a requirement a test can see, stated as how far a producer may run ahead of its consumer and measured with fakes at each end. Memory is a quota the host's units and slices allot (opsctl D19), not a resource that grows with the data.

**Wire shape.** None of its own; this is how a pass over the store is worked, as Storage is how a list is served. The page's key is the walk's order, compared as a row value as in Storage, and the next page starts after the last key the previous one read, never at an offset.

**Shared code.** `appkit/db` for the open path. Contract: the app's own design, which names each walk's key, its page size and what each unit holds, and for each stream its buffers and how far each producer may run ahead of its consumer.

**Precedent.** `candidates`: its ingest, derive, judge and gone-marking each work in pages of `passes.BatchSize` rows, one query and one write transaction per page. For bytes, `opsctl`: D01's `host.Exec` hands a process's output to a writer as it is produced and its `aws.PutObject` uploads a body of unknown length part by part; D12, D13 and D14 stream backups, snapshots and restores through tar and zstd, staging on disk what a restore must see whole before it swaps it in, each bound a requirement measured with fakes at each end.

## Calls from another site

**Rule.** A page of a site outside the suite calls an app only when the app's manifest says so, for one origin and one path prefix, and always as nobody. The manifest sets `guests = true` and holds a `[pages]` table with `origin`, exactly `https://<host>`, and `path`, a prefix that begins and ends with `/` and is outside `/api/` and `/mcp/`. The app sets no CORS header and answers no preflight: nginx does both. Everything the app serves under the prefix is public, so it trusts nothing about who is calling.

**Wire shape.** A request under the prefix reaches the app with no `X-User-Id`, `X-User-Email`, `Cookie` or `Authorization`, and with its `Origin` as sent. The page may send `GET` and `POST` with a `Content-Type`, without credentials, and may read any answer, nginx's own errors included.

**Shared code.** None in appkit. Contract: opsctl D08 for the table and D06 for nginx; sandbox D05 and D06 do the same for a sandbox.

**Precedent.** `scheduler`, whose visitors' pages are on the owner's site.

## News between services

**Rule.** Inside a service, a database transaction; between services, emit an event and move on. The emitter's part is done once the event is emitted: it waits for no answer, and keeps no retry of its own and no record of what is owed. It emits after the commit, and the event tells the whole thing as it then stands, not only what changed, so a later event about the same thing makes up for a lost one and the same event twice does no harm. The acceptor judges which events matter to it; one that is nothing to it is skipped, not failed. A question to another service, whose answer the caller needs, is not news and stays a direct call.

An event can be lost before the events app has it: appkit's emitter queues it in memory and retries for a few minutes, then reports it lost, and a crash loses what was queued. That is accepted, and a design says what a lost event leaves wrong. Once the events app has it, delivery is at least once: a failed delivery is retried a set number of times, then the acceptor's deliveries pause, its events kept, until an agent resumes them or skips the one that failed. So a skip answered as a failure stops everything behind it.

**Wire shape.** An event is a name and flat attributes, each a string, a number or a boolean, under exactly the keys its emitter declares. The acceptor answers `ok`, `skip` or `error`.

**Shared code.** `appkit/events`: `Emitter`, `Emission`, `Handlers`, `DeliveryHandler`, `DeclarationsHandler`, `OK`, `Skip`, `Fail`. Contract: `appkit/specs/design/D17-events-record.md` to `D20-events-delivery.md`; for what the events app does with an event, `events/specs/design/D04-store.md` and `D07-delivery.md`.

**Precedent.** `ledger`, which emits `transaction.posted` with every posting; `candidates`, which accepts events and skips those that are nothing to it.

Later entries, each its own discussion and not written yet: retention by count and age; per-owner against space-wide lists; refusal words.
