# Cross-account isolation under the protected group guard

The third protected-programs build at `0432ce30` found conflicting membership requirements in `D15-machine.md`. R-0ITC-KYHZ requires removing a user from supplementary groups outside its exceptions. When protected work is disabled, the exception for a protected group name prefix covers only the user's own account. R-13JN-323S forbids changes to protected account groups whenever a placement named `protected` is present.

Use a state with active account `acme` declaring protected group `acme_books`, active account `bravo` with user `bob`, and a legacy placement named `protected`. If `/etc/group` lists `bob` as a member of `acme_books`, no exception in R-0ITC-KYHZ applies. Isolation must run `gpasswd --delete bob acme_books`, which R-13JN-323S forbids. The build run applies the guard and leaves R-0ITC-KYHZ open.

Specify whether cross-account isolation may change protected group membership while the guard is active, and make both requirements agree about that case.
