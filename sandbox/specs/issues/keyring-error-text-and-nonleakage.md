# Keyring error diagnostics can require exposing an earlier value

The sandbox build-spec run at `4b0c0306` found incompatible keyring requirements in D05. R-BTVI-ZZ4M forbids a value a lookup gives from appearing in stdout or stderr. R-2AYD-WLNE and R-S4YJ-6DOH require quoting the text of failed and unavailable lookups in the cases below.

For example, let the lookup of `FOO` succeed with the made-up value `keyring-sentinel`. Let the next variable's lookup exit 1 with empty stdout and `failed with keyring-sentinel` in its merged output. R-2AYD-WLNE requires quoting the output, while R-BTVI-ZZ4M forbids including `keyring-sentinel`. The same conflict occurs if the second lookup returns an error with that text, because R-S4YJ-6DOH requires quoting the error text.

The build run cannot choose which text to change. Revise the contract to specify how a diagnostic treats values already returned by the keyring.
