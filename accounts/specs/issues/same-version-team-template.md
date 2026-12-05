# Team template changes at the same host version

Filed during the second protected programs build-spec run against `3116a2ba`.

`D04-store` R-50PQ-7WUW requires two `Desired` results with the same version to match except for five listed cases. Neither `TemplateURL` nor `TemplateRef` is an exception. R-VKCU-UUYO requires a successful `SetTemplateSettings` update to leave every host's version unchanged, and R-VLKR-8MPD requires the next `Desired` result to return the updated setting with that same version. R-PKAD-JM2E requires `Desired` to use the stored host version.

For a fresh non-deleted host, call `Desired`, update the template ref to `v2` through `SetTemplateSettings`, then call `Desired` again. The calls must return different refs at the same version. `TestTemplateSettingsUpdateAndDesired` in `internal/store/template_test.go` already checks this behavior. A build cannot also make those two results equal while preserving the settings contract. R-50PQ-7WUW remains open.

Replace R-50PQ-7WUW with a requirement that permits `TemplateURL` and `TemplateRef` changes made by `SetTemplateSettings` at the same host version. Preserve the other exceptions and the requirement that version bumps share a transaction with the desired-state change.
