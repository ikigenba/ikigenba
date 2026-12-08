package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// R-QKZV-SO5E.
func TestProtectConstants(t *testing.T) {
	type wireName string
	got := [...]wireName{ProtectKey, ProtectDone, ProtectNoFile, ProtectNotRegular, ProtectHardLinked, ProtectFailed}
	want := [...]wireName{"ikigenba.accounts/protect", "done", "no_file", "not_regular", "hard_linked", "failed"}
	if got != want {
		t.Fatalf("protect wire names = %q, want %q", got, want)
	}
}

// R-QM7S-6FW3, R-CI4X-1CBZ.
func TestProtectWireObjects(t *testing.T) {
	// Struct conversion checks the ordered Go fields independently of their JSON tags.
	_ = struct {
		Account string
		GID     int64
		UID     int64
		Name    string
		Answers ProtectAnswers
	}(Protect{})
	_ = struct {
		Done       json.RawMessage
		NoFile     json.RawMessage
		NotRegular json.RawMessage
		HardLinked json.RawMessage
		Failed     json.RawMessage
	}(ProtectAnswers{})
	const success = `{"content":[{"type":"text","text":"x"}]}`
	const refusal = `{"content":[{"type":"text","text":"y"}],"isError":true}`
	want := Protect{"acme", 20000, 20010, "ledger", ProtectAnswers{
		Done: json.RawMessage(success), NoFile: json.RawMessage(refusal),
		NotRegular: json.RawMessage(refusal), HardLinked: json.RawMessage(refusal), Failed: json.RawMessage(refusal),
	}}
	const wire = `{"account":"acme","gid":20000,"uid":20010,"name":"ledger","answers":{"done":` + success + `,"no_file":` + refusal + `,"not_regular":` + refusal + `,"hard_linked":` + refusal + `,"failed":` + refusal + `}}`
	raw, err := json.Marshal(want)
	if err != nil || string(raw) != wire {
		t.Fatalf("marshal Protect = %s, %v, want %s", raw, err, wire)
	}
	var decoded Protect
	if err := json.Unmarshal(raw, &decoded); err != nil || !reflect.DeepEqual(decoded, want) {
		t.Fatalf("unmarshal Protect = %+v, %v, want %+v", decoded, err, want)
	}
}

// R-CI4X-1CBZ.
func TestProtectAnswersRoundTripAsJSONValues(t *testing.T) {
	// Fifteen object/array pairs enclose an object and its array at level 32.
	deep := strings.Repeat(`{"items":[`, 15) + `{"values":[true,null,2]}` + strings.Repeat(`]}`, 15)
	input := Protect{
		Account: "é<tag&>", GID: 20000, UID: 20010, Name: "ledger\u2029",
		Answers: ProtectAnswers{
			Done:       json.RawMessage("{\x22\x22:\x22\u2028\x22}"),
			NoFile:     json.RawMessage(`{"t":"<&>"}`),
			NotRegular: json.RawMessage(" { \n \"items\": [ \"é\", true, null, 2 ] } "),
			HardLinked: json.RawMessage(`{"t":"\u003c\u0026\u003e","done":false}`),
			Failed:     json.RawMessage(deep),
		},
	}
	wire, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var got Protect
	if err := json.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	if got.Account != input.Account || got.GID != input.GID || got.UID != input.UID || got.Name != input.Name {
		t.Fatalf("Protect fields changed after round trip: %+v", got)
	}
	var encoded struct {
		Answers map[string]any `json:"answers"`
	}
	if err := json.Unmarshal(wire, &encoded); err != nil {
		t.Fatal(err)
	}
	for _, answer := range []struct {
		name      string
		got, want json.RawMessage
	}{
		{"done", got.Answers.Done, input.Answers.Done},
		{"no_file", got.Answers.NoFile, input.Answers.NoFile},
		{"not_regular", got.Answers.NotRegular, input.Answers.NotRegular},
		{"hard_linked", got.Answers.HardLinked, input.Answers.HardLinked},
		{"failed", got.Answers.Failed, input.Answers.Failed},
	} {
		var gotValue, wantValue any
		if err := json.Unmarshal(answer.want, &wantValue); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(encoded.Answers[answer.name], wantValue) {
			t.Errorf("%s: marshalled JSON value = %v, want %v", answer.name, encoded.Answers[answer.name], wantValue)
		}
		if err := json.Unmarshal(answer.got, &gotValue); err != nil {
			t.Fatalf("%s: decode %s: %v", answer.name, answer.got, err)
		}
		if !reflect.DeepEqual(gotValue, wantValue) {
			t.Errorf("%s: round trip changed JSON value from %s to %s", answer.name, answer.want, answer.got)
		}
	}
}

// R-CI4X-1CBZ.
func TestProtectMarshalsZeroValuedFields(t *testing.T) {
	wire, err := json.Marshal(Protect{})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"account": "", "gid": float64(0), "uid": float64(0), "name": "",
		"answers": map[string]any{
			"done": nil, "no_file": nil, "not_regular": nil, "hard_linked": nil, "failed": nil,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("marshal Protect with zero-valued fields = %s, want %v", wire, want)
	}
}

// R-QIK3-14O0.
func TestDecodeStateWithLegacyProtectMembers(t *testing.T) {
	const raw = `{"protocol":1,"host":"host01","version":5,"accounts":[{"slug":"protected","gid":20000,"state":"active","protected_uid":20010,"groups":[{"name":"protected_books","gid":20011,"members":["daffy"]}],"programs":[]}],"backup":{"restores":[{"id":"op_1","account":"protected","kind":"files","path":"notes.txt","user":"","as_of":"2026-11-18T12:00:00Z","protected":true}]}}`
	want := DesiredState{
		Protocol: Version, Host: "host01", Version: 5,
		Accounts: []Account{{Slug: "protected", GID: 20000, State: AccountActive, ProtectedUID: 20010}},
		Backup: &Backup{Restores: []RestoreRequest{{
			ID: "op_1", Account: "protected", Kind: RestoreFiles, Path: "notes.txt",
			AsOf: time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC),
		}}},
	}
	got, err := DecodeState(strings.NewReader(raw))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decode legacy state = %+v, %v, want %+v", got, err, want)
	}
}

// R-QJRZ-EWEP.
func TestDecodeReportWithLegacyProtectMember(t *testing.T) {
	const raw = `{"protocol":1,"attempted":3,"applied":3,"seeds":[],"protected":[{"gid":20000,"reason":"not_backed_up","programs":[]}]}`
	got, err := DecodeReport(strings.NewReader(raw))
	if err != nil || got.Protocol != Version || got.Attempted != 3 || got.Applied != 3 || len(got.Seeds) != 0 {
		t.Fatalf("decode legacy report = %+v, %v", got, err)
	}
	encoded, err := json.Marshal(got)
	if err != nil || strings.Contains(string(encoded), `"protected":`) {
		t.Fatalf("encode decoded report = %s, %v", encoded, err)
	}
}
