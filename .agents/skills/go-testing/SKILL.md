---
name: go-testing
description: How a given kind of requirement is proved by a test in a Go program. Load when writing or judging tests in a Go repo, as build-spec and audit-spec say.
---

# Proving requirements in Go

A list of accepted ways to prove a kind of requirement with a Go test. Whoever writes a test and whoever judges it use the same list: when a requirement is of a kind listed here, the listed way proves it, and a test that does less does not.

Each entry says what is to be proved, how, and gives a short example, with who decided it and when. To add one, add an entry at the end in the same shape.

What does not belong here:

- What a requirement should say. That is design, and belongs to `draft-design`.
- One repo's conventions, such as its gates or layout. Those belong in that repo's `AGENTS.md`.
- General Go style, or anything not about proving a requirement.

## A public name is a constant

Use the name where only a constant is allowed, in an external test file (`package x_test`). If the name stops being a constant, or stops being public, the test file no longer compiles and the gate fails. This is proof by use, not by reading source. (owner, 2026-12-31)

```go
package email_test

const _ = email.AccessURL               // must be a constant
const _ time.Duration = email.Timeout   // must be a constant of this type
```

When a test could not prove that a name is a constant, the requirement should say only that the name exists (owner, 2026-12-31).

## A public type has exactly these fields

Read the type's fields with run-time reflection and compare their names, types and order to the list the requirement gives. Reflection on a compiled type is use, not reading source, so it proves the requirement (owner, 2026-12-31). Parsing the source file to find the fields does not.

```go
func TestConfigFields(t *testing.T) {
	want := []string{"HTTP *http.Client", "Key string", "Account string"}
	typ := reflect.TypeOf(email.Config{})
	var got []string
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Config fields = %v, want %v", got, want)
	}
}
```

## Something happens after a length of time

Set the duration low through the setting the design declares and observe the outcome, or give the code a clock the test moves forward. A test never sleeps for the real duration, and never passes by waiting for a real hour, day or date. (owner, 2027-01-01)

```go
func TestSessionGoesSilent(t *testing.T) {
	svc := presence.New(presence.Config{SilentAfter: 50 * time.Millisecond})
	svc.Register("a@host")
	time.Sleep(100 * time.Millisecond)
	if got := svc.State("a@host"); got != presence.Silent {
		t.Fatalf("state = %v, want silent", got)
	}
}
```
