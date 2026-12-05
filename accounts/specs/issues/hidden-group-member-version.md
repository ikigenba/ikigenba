# Removing a group member already hidden from desired state

Filed in the fifth accounts protected-programs build against design commit `c7407331`. On a nonwithheld host, a user can reach `UserRemoving` while still holding a group membership. R-IPBD-LFPE retains the membership until report purge, and R-AR78-HA45 hides members in `UserRemoving` from `Desired`. The public store scenario in `TestGroupMembershipUpdatesAndPurges` exercises this state.

Before that purge, a public Store API probe removed the user through `RemoveGroupMemberAs`. The stored group lost the member and the version rose from 9 to 10. The full desired payloads compared equal after normalizing the version. D04 R-R2X1-UBH1 and D19 R-RCO8-WHEL require that increment on a nonwithheld host. The second clause of R-AW2U-0D2X requires the increment to accompany a change to the desired payload.

The build omits the increment for this removal and leaves R-R2X1-UBH1 and R-RCO8-WHEL open. Make the increment conditional on the removed member being visible in `Desired`, or make the version-only increment an explicit exception to R-AW2U-0D2X.
