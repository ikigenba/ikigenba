# Kept stream walks after protected work is disabled

The third protected-programs build at `0432ce30` found conflicting Linux backup requirements in `D15-machine.md`. R-2DVT-MCA6 requires the backup manifest and exclusions to come from the last kept stream walk. R-2JZB-J6ZN requires `Lstat` on each database that walk streamed and a manifest line for each readable database. R-13JN-323S prohibits choosing or walking protected databases when a placement named `protected` is present.

Complete `Host.Stream` for active account `acme` while its protected work is enabled and keep a walk containing a readable WAL database under its protected directory. Add a legacy placement named `protected` to the next state without changing the disk or `acme`'s placement, then call `Host.Backup` before another stream pass. The earlier walk still qualifies. The same protected database must appear in its manifest under R-2DVT-MCA6 and R-2JZB-J6ZN, and must be skipped under R-13JN-323S. The build run applies the guard and leaves the two manifest requirements open.

Define the manifest and exclusions from the kept walk after filtering it by the protected-work predicate for the backup's current state.
