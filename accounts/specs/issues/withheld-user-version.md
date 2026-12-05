# Adding a user while its host is withheld

Filed in the fifth accounts protected-programs build against design commit `c7407331`. D04 R-RE6S-D0NP accepts a fresh user in an existing active account while the host is withheld, and R-IJ7V-OKZX requires the call to increment the host's version. R-PHUK-S2L0 hides the host's accounts and users after `Retire` and before `Admit`. The restore overlay in R-SWN0-F5KI depends on the existing accounts and restore paths, which adding a user leaves unchanged.

A public Store API probe called `Desired` after `Retire`, added a user with `AddUser`, and called `Desired` again before `Admit`. The version rose from 4 to 5. The full payloads compared equal after normalizing that field. The mandatory increment conflicts with the second clause of R-AW2U-0D2X, which requires the increment to accompany a change to the desired payload.

The build kept the existing `AddUser` behavior and left R-AW2U-0D2X open. Specify whether to defer the version increment until admission, refuse the mutation during withholding, or explicitly allow this version-only increment.
