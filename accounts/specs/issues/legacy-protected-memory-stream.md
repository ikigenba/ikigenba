# Protected database streaming in the memory machine

The third protected-programs build at `0432ce30` found conflicting streaming requirements in `D15-machine.md`. R-YJ1G-3C32 requires `Memory.Stream` to put every WAL-mode database on a backed-up account's disk when credentials are present. R-13JN-323S forbids streaming protected databases when any placement is named `protected`.

Call `Memory.AddDatabase` for active account `acme` with `protected/data/ledger/books.db` in WAL mode. This is a protected database path in R-DVE9-M8WZ. Then call `Memory.Stream` with matching storage, valid backup credentials, and a legacy placement named `protected`. Its injected `Put` both must and must not receive `protocol.AccountPrefix("acme") + "protected/data/ledger/books.db"`. The build run applies the guard and leaves R-YJ1G-3C32 open.

Qualify R-YJ1G-3C32 so a protected database is eligible for streaming only while protected work is enabled for its account. Ordinary databases remain eligible under the existing conditions.
