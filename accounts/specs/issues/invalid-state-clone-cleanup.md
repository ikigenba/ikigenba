# Clone cleanup after invalid state

Filed in the fourth accounts protected-programs build against design commit 37fe7bce. D15 R-OANH-JH1Y requires `Apply` to reject an invalid placement before any other work, having executed and written nothing. D15 R-X20F-ORL8 requires `Apply` to leave nothing at `CloneDir` on every return, regardless of what was there when it was called.

A host with an existing clone and a state naming an active or removed account `protected` reaches both rules. The regression test observes the invalid-state error and verifies the existing clone is untouched. Deleting that clone would change the filesystem on the invalid-state path. The same tension applies when the invalid state is rejected for another slug or under R-YRKQ-RQ9X.

Qualify the clone cleanup rule to cover success and failures after state validation. Keep invalid-state rejection free of filesystem changes.
