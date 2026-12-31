# D02-cli

scheduler as a command: what `cli.Run` does with the arguments of a `cli.Process`. With no arguments it serves, and everything from there is `D03-serve`. The commands are for the operator and for the platform's tools: `--version` prints the release identity, `manifest` the deployment manifest that `D12-on-a-space` declares, `--help` the help text, and `db status` which migrations the database has had and which are pending.

The release identity comes from the host, through appkit, and is not built into the binary. A binary run where the host gave none prints an empty line and still succeeds, so a missing identity is visible and breaks nothing.

`db status` only looks. What it prints is appkit's report, passed on unchanged, so scheduler states nothing about its lines. Before the first start there is no database: every migration is then pending, and the command creates none.

Anything else is a usage error. The diagnostic names the first argument scheduler does not take. `db` alone is refused as itself, because it is no command without its second word; an argument after a whole command is refused whatever it says. The message calls an argument that begins with `-` an option and any other a command, and the detail points to `--help`; the help text itself never goes to the standard error. The words are copy.

A command needs no setting and no socket, so it works on a host where scheduler is not configured yet, or whose settings are wrong, which is when an operator needs it. It changes and creates no database and adds nothing to the trail.

The three exit codes tell a caller's mistake from trouble on the host: 2 for arguments or settings that are wrong or a socket not passed in as it should be, 1 for a socket passed in that can't be taken, a database that can't be opened or read, or a server that failed, 0 for success.

The arguments are the only outside input here. No command has more than two, the operating system bounds their length, and a refused one is repeated whole. The report of `db status` has one line per migration, those scheduler carries and any the database records besides, so it grows with releases and not with calls.

## REQUIREMENTS

- R-14YV-0QWQ: The `internal/cli` package MUST export the untyped integer constants `ExitSuccess = 0`, `ExitServerFailed = 1` and `ExitUsage = 2`, and the string constant `Usage`, the help text, a non-empty copy constant whose last byte is a newline.
- R-G8NJ-JZT5: When `Args` is exactly `["--version"]`, `["manifest"]` or `["--help"]`, `Run` MUST write exactly `p.Version + "\n"`, `Manifest` or `Usage` to `Stdout`, nothing to `Stderr`, and return `ExitSuccess`.
- R-166R-EINF: When `Args` is exactly `["db", "status"]`, `Run` MUST write to `Stdout` exactly what appkit's `db.Status` writes for `state/scheduler.db` under `Dir` and the root package's `Migrations()`, and return `ExitSuccess` with nothing on `Stderr`, or, when that returns an error, write `scheduler: ` and its text on one line, newlines as spaces, to `Stderr` and return `ExitServerFailed`.
- R-17EN-SAE4: On any `Args` but none, `--version`, `manifest`, `--help` and `db status`, `Run` MUST write to `Stderr` `scheduler: `, a message that holds as given the first argument it does not take, which is `db` when that stands alone, an empty line and further detail that does not hold `Usage`, write nothing to `Stdout`, and return `ExitUsage`.
