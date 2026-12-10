# CLI requester fallback proof conflicts with the socket restriction

The sandbox build-spec run at `4b0c0306` requires the missing socket in the proof for R-5T0Y-TDQP to be inside the test's temporary directory. The run explicitly excludes paths under `/run/user` for this proof.

D01 R-5T0Y-TDQP requires comparing two `up` calls with a stored token and `Deps.EUID` set to `4294967294`, one with a nil `Deps.Request` and one with `seam.Request`. D04 R-STC2-QL2C sends that check to auth's socket. D03 R-FLJ7-DXD3 defines the resulting path as `/run/user/4294967294/sandbox/<port>/auth.sock`. `sandbox/AGENTS.md` explicitly permits that path for this test, which conflicts with the run's restriction.

The direct requester test for R-BXWF-H4IB can pass a missing path in a temporary directory. It exercises `seam.Request` in isolation, so it cannot prove that `cli.Run` selects it when `Deps.Request` is nil. Changing auth's socket resolution would change the contract that the build run must preserve.

Resolve by allowing the prescribed missing path for the CLI fallback proof, or by revising the fallback's test contract to exercise it with a test-owned socket path.
