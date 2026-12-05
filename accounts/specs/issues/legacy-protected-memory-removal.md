# Guarded removal in the memory machine

The third protected-programs build at `0432ce30` found conflicting postconditions in `D15-machine.md`. R-0XG5-67EB requires a successful `Memory.Apply` to leave no group, program, or generation state for every removed account. Its protected-enabled condition qualifies the separate active-account clause. R-13JN-323S explicitly applies to `Memory.Apply` and forbids deleting a protected account group whenever a placement named `protected` is present, including a removed placement.

Apply a state with active account `acme` and an installed protected program that belongs to group `acme_books`. Then apply a state on the same disk with `acme` marked removed and a legacy account named `protected` present. The ordinary removal can succeed, but `Memory.State().Groups` must both omit `acme_books` under R-0XG5-67EB and retain it under R-13JN-323S. The build run cannot change either contract. The implementation honors the guard and leaves R-0XG5-67EB open.

Qualify the removed-account clause of R-0XG5-67EB so ordinary removal still proceeds and protected groups, programs, and generation state are preserved while the guard is active, matching the Linux removal requirements R-0TSG-0W68 and R-0V0C-ENWX.
