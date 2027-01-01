# D03-store

mailbox's records, in SQLite through appkit's `db`: who holds which name, and the messages sent to each. They are in one file, `state/mailbox.db`, and `internal/store` is the only package that reads or writes them. Its only caller is `internal/api`, which checks every value a client sends before handing it over. What registering, sending, waiting, listing and ending do is stated once, over HTTP, in `D04-http`; this document declares the methods they are done with, what those hold in memory, and that the records last.

## The records

An **address** is a name on a host, and belongs to one signed-in user; the same address of another user is another mailbox. It keeps its state, when it was last heard from, the session that holds it, and the number up to which its messages are confirmed. It is there from the first time a session registers it and is never removed: ended is a state.

A **session** is a user, a host, a session id and a process, and all four must match the registration for it to hold the name. What a session id on a host was last called is kept too, so that one that resumes gets its name back without giving it.

A **message** has its number, the sender's address, the time and the text. It is written before anyone is told of it. Its number is higher than that of every earlier message, whatever the address, so no two messages share one and the numbers within one mailbox may skip.

Times are kept as UTC Unix milliseconds, as the suite's newest stores do.

Nothing deletes a record in this version, so the file grows with use, and only the file.

## What is held in memory

No method holds more as the records grow.

- `Register`, `Listen` and `Send` read single records by their key. `Send` holds the one text it was given, and to a name without a host it reads two addresses at most, enough to know that there is more than one.
- `End` without a session id ends the names one process holds, and is bounded by those.
- `List` holds one page and one entry more. The database filters and orders, along the key the page is cut by. A filter that matches little makes it pass over more entries than it returns, at most all the addresses of that one user, and it holds none of those.
- `Unconfirmed` holds `BatchSize` messages, which at the longest text is 256 KiB, so that many waits answered at once, as after a restart, stay small together. Its caller writes a batch out before it asks for the next. Confirmed messages are not read again, so a long history costs a wait nothing.
- `Watch` holds a few values for each open wait and no message. The number of waits held open is limited in `D04-http`.

## Being told of a change

A caller that wants to be held asks `Watch` first and reads `Unconfirmed` after. A message sent before `Watch` is then in what it reads, and one sent later closes the channel, so none falls between. The channel says only that something changed; what changed is read from the records, and so is a loss of the name or a failing database. It works within the one process that runs, which is the database's only writer.

An answer is for one address. `Listen` says which, and `Unconfirmed` is asked for that one and fails once the session no longer holds it, also when it holds another by then. So no answer mixes two mailboxes.

## Recorded decisions

- **The process is part of a session.** A resumed session keeps its id, and a late call from the process that died must not act for the resumed one.
- **Confirmed is a number on the address, not on the session.** A new holder is handed what the former one left unconfirmed, and nothing is lost when a name changes hands. Only the holder can raise it, and it never goes down.
- **A confirmation must be the number of a message sent to the address the session now holds.** A number above the newest would confirm messages not yet sent. A session that went on to another name could, with its old number, confirm messages of the new mailbox that nobody has seen; since no two messages share a number, that is refused too.
- **Confirmed messages are kept.** Nothing deletes or expires a message in this version, and no call reads a confirmed one again.
- **Silence is worked out when someone asks.** What is kept is when the address was last heard from. No timer looks for silence and nothing is written when it begins, so an idle mailbox does no work.
- **An open wait is contact for as long as it is open.** A session in a long hold is listening, not silent. One that lost the address meanwhile leaves no trace on it when its wait ends. That a wait is open is kept in memory only, since writing it down again and again would be work while nothing happens. After a restart the address may therefore count as last heard from when its last wait began, until the client comes back.
- **Lost to another and holding none are two errors.** A client can then tell that it was taken over from that it was ended.

## REQUIREMENTS

- R-53X9-X3OF: The `internal/store` package MUST export `const BatchSize = 4`; the string constants `Registered = "registered"`, `Listening = "listening"`, `Silent = "silent"` and `Ended = "ended"`; the distinct non-nil errors `ErrNoName`, `ErrTaken`, `ErrNoAddress`, `ErrAmbiguous`, `ErrConfirm` and `ErrUnreachable`; and `const Unreachable string`, a non-empty copy constant holding no newline.
- R-93DG-I2W1: The `internal/store` package MUST export `type Config struct { Now func() time.Time; Silent time.Duration }`, `type Store`, `func New(d *db.DB, cfg Config) *Store`, `type Session struct { User, Host, ID, Process string }`, `type Address struct { Name, Host, State string; LastHeard time.Time }` with the method `String() string`, which gives `Name`, `@` and `Host`, `type Message struct { Number int64; From string; Sent time.Time; Text string }` and `type Filter struct { State, Host, Name string }`, each struct with exactly these fields in this order, `db` being appkit's package.
- R-5556-AVF4: `*store.Store` MUST have the methods `Register(ctx context.Context, s Session, name string) (address string, err error)`, `End(ctx context.Context, s Session) error`, `Send(ctx context.Context, s Session, to, text string) (address string, number int64, err error)`, `List(ctx context.Context, user string, f Filter, after Address, limit int) (addresses []Address, more bool, err error)`, `Listen(ctx context.Context, s Session, confirm int64) (address string, err error)`, `Unconfirmed(ctx context.Context, s Session, address string, after int64) ([]Message, error)` and `Watch(s Session) (changed <-chan struct{}, release func())`; an empty `name` asks for the name that host and session id last had, an empty `Session.ID` given to `End` means every session of that user, host and process, a `confirm` of 0 confirms nothing, and the `address` that `Register`, `Listen` and `Send` return and `Unconfirmed` takes is spelled as `Address.String` gives it, that of `Register` and `Listen` being the one the session holds and that of `Send` the one the message went to.
- R-56D2-ON5T: A `Store` method that returns an error MUST return one that `errors.Is` matches to `ErrTaken` from `Send`, `Listen` and `Unconfirmed` for a session whose name another session took over, `ErrNoName` from those three for any other session that holds no name, from `Unconfirmed` for a session that holds another address than the one given, and from `Register` when no name is given and there is none to go back to, `ErrNoAddress` from `Send` to an address or a name never registered, `ErrAmbiguous` from `Send` to a name without a host that several addresses have, `ErrConfirm` from `Listen` when `confirm` is neither 0 nor the number of a message sent to the address the session holds, and `ErrUnreachable` from every one of them when the database fails.
- R-9715-NE44: `Store.List` MUST return the first `limit`, from 1 to appkit's `paging.MaxLimit`, of the user's addresses that match every non-empty field of the `Filter` and come after the `Name` and `Host` of `after`, ordered by `Name` then `Host` byte by byte, the zero `Address` coming before all of them, with `more` true exactly when further ones match; `*` in `Filter.Name` stands for any run of characters, an empty one included, and everything else in a `Filter` is compared exactly.
- R-57KZ-2EWI: `Store.Unconfirmed` MUST return, in ascending order of `Number`, the unconfirmed messages of the given `address`, while the session holds it, whose `Number` is above `after`, the first `BatchSize` of them when there are more, and none without an error when there are none.
- R-NE2U-7O1I: The channel `Store.Watch` returns MUST stay open while nothing changes for the session and be closed once, after `Watch` returned, a message is sent to the address the session holds or the session stops holding it, and by then the message MUST be stored, so that reading on with `Store.Unconfirmed` reaches it, or `Store.Unconfirmed` MUST give that loss's error; this holds for every one of several watches of one session.
- R-NFAQ-LFS7: From `Store.Watch` until its `release` is called, `Store.List` MUST give the address the session holds a `LastHeard` of the present `Config.Now` and never the state `Silent`, however long that is, and after the last `release` the address counts as last heard from at that moment if the session still holds it, and is left as it is if not.
- R-9BWR-6H2W: The records MUST be kept in `state/mailbox.db` under `cli.Process.Dir`, and a run of `cli.Run` with the `Dir` of an earlier one MUST go on from them: the addresses with their states and the sessions that hold them, the name a session id last had, the messages, and what was confirmed.
