# Legacy protected account unplace has conflicting version rules

Filed during the second protected programs build-spec run against `3116a2ba`.

`D04-store` R-SP65-L33S requires `Finish` to add 1 to the host version when it completes the unplace of an account named `protected`. R-PRLR-U8IK requires `Finish` to leave the version unchanged unless it changes the host's stored data volume or disk sizes, or completes a replacement that still carries its restore overlay. R-4VU4-OTW4 disallows host field changes for an unplace.

For a host with a legacy `protected` account and its pending unplace, call `Finish` for that operation with an empty update. The operation satisfies none of the version bump conditions in R-PRLR-U8IK. R-SP65-L33S requires the same call to increment the version. The build keeps the existing version behavior, so the finish does not notify version watchers that protected work is available again. R-SP65-L33S remains open.

Replace R-PRLR-U8IK with a requirement that also permits the legacy unplace bump specified by R-SP65-L33S.
