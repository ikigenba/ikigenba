# Placement exposes a protected UID on a legacy host

Filed during the second protected programs build-spec run against `3116a2ba`.

`D04-store` R-9IPT-7IJ3 requires a successful `PlaceAccount` to allocate and retain the next UID after the GID and requires `Desired` to expose that protected UID. R-SKAK-2050 requires `Desired` to expose 0 for every account on a host that still holds an account named `protected`. The placement guards allow a new ordinary account on a running legacy host with space.

On a non-withheld running host with a legacy account named `protected`, place `acme` successfully and call `Desired`. The new account's stored protected UID is nonzero. The response field must contain both that UID and 0. The build keeps the stored allocation and uses the zero value on the legacy host so the daemon leaves the legacy directory alone. R-SKAK-2050 remains open.

Replace R-9IPT-7IJ3 with a requirement that preserves UID allocation and delegates exposure in `Desired` to R-SKAK-2050, as R-SNY9-7BD3 does.
