# Token error diagnostics can require exposing the stored token

The sandbox build-spec run at `4b0c0306` found incompatible token-check requirements in D04. R-STC2-QL2C supplies the stored bearer token to `Deps.Request` in the Authorization header. A requester can return an error whose text includes that token. R-J6UT-4DUF requires printing the complete error text as a printed name, which leaves bearer-token characters intact. R-JAII-9P2I forbids printing the stored token, including when the requester returns an error.

For example, store a made-up bearer token consisting of `ikp_` and 32 lowercase hexadecimal characters. Have the requester return an error whose text is `rejected ` followed by the stored bytes. The two requirements disagree about whether those bytes must be on stderr for that same invocation. After a 403, the replacement command can also return diagnostic text containing the previously stored token. The exact external and runner error diagnostics in R-DS4E-MLQZ and R-DUK7-E58D then conflict with R-JAII-9P2I in the same way.

The blanket byte exclusion also conflicts with D05 R-B43S-E58Y when a manifest environment value independently happens to equal the stored token. R-JHTW-KBIO requires passing that value to the replacement command unchanged. Both requirements describe the pre-existing manifest value, even though it did not come from the token file.

The build run cannot choose which text to change. Revise the contract to specify what gets redacted before formatting diagnostics, which text remains exact, and whether the exclusion applies to values obtained from the token file or to all matching bytes.
