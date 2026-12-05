package protocol

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// R-IXF9-7PPC, R-IYN5-LHG1, R-K02G-55I6.
func TestProtectedConstants(t *testing.T) {
	type wireValue string
	got := [...]wireValue{
		ProgramInstalling, ProgramInstalled, ProgramRemoving,
		ReasonNoSource, ReasonNotRegular, ReasonOutsideHome, ReasonTooLarge, ReasonNoGroup, ReasonNotBackedUp, ReasonFailed,
	}
	want := [...]wireValue{
		"installing", "installed", "removing",
		"no_source", "not_regular", "outside_home", "too_large", "no_group", "not_backed_up", "failed",
	}
	if got != want {
		t.Errorf("protected wire values = %q, want %q", got, want)
	}
	if got, want := [...]uint32{MaxProgramBytes, MaxGroups, MaxPrograms, MaxProtected}, [...]uint32{200_000_000, 40, 20, 50}; got != want {
		t.Errorf("protected bounds = %v, want %v", got, want)
	}
}

// R-IUZG-G67Y, R-IW7C-TXYN, R-JYUJ-RDRH.
func TestProtectedWireObjects(t *testing.T) {
	_ = struct {
		Name    string
		GID     int64
		Members []string
	}(Group{})
	_ = struct {
		Name       string
		Group      string
		Data       string
		Generation int64
		State      string
		SourceUID  int64
		SourcePath string
		Discard    bool
	}(Program{})
	_ = struct {
		GID      int64
		Reason   string
		Programs []ProgramReport
	}(Protected{})
	_ = struct {
		Name       string
		SHA256     string
		Generation int64
		Reason     string
	}(ProgramReport{})

	group := Group{"acme_books", 20011, []string{"daffy"}}
	program := Program{"ledger", "acme_ledger", "ledger", 4, ProgramInstalling, 20001, "/home/daffy/ledger", false}
	protected := Protected{20000, "", []ProgramReport{{"ledger", "", 4, ReasonNoSource}}}
	groupJSON := `{"name":"acme_books","gid":20011,"members":["daffy"]}`
	programJSON := `{"name":"ledger","group":"acme_ledger","data":"ledger","generation":4,"state":"installing","source_uid":20001,"source_path":"/home/daffy/ledger","discard":false}`
	protectedJSON := `{"gid":20000,"reason":"","programs":[{"name":"ledger","sha256":"","generation":4,"reason":"no_source"}]}`
	for _, tc := range []struct {
		value any
		want  string
	}{
		{group, groupJSON},
		{program, programJSON},
		{protected, protectedJSON},
		{Group{}, `{"name":"","gid":0,"members":null}`},
		{Program{}, `{"name":"","group":"","data":"","generation":0,"state":"","source_uid":0,"source_path":"","discard":false}`},
		{Protected{}, `{"gid":0,"reason":"","programs":null}`},
		{ProgramReport{}, `{"name":"","sha256":"","generation":0,"reason":""}`},
	} {
		got, err := json.Marshal(tc.value)
		if err != nil || string(got) != tc.want {
			t.Errorf("marshal %T = %s, %v, want %s", tc.value, got, err, tc.want)
		}
	}
	stateJSON := `{"protocol":1,"host":"host01","version":5,"accounts":[{"slug":"acme","gid":20000,"state":"active","protected_uid":20010,"groups":[` +
		groupJSON + `],"programs":[` + programJSON + `]}]}`
	want := Account{"acme", 20000, AccountActive, 20010, []Group{group}, []Program{program}}
	state, err := DecodeState(strings.NewReader(stateJSON))
	if err != nil || !reflect.DeepEqual(state.Accounts, []Account{want}) {
		t.Errorf("decode account = %+v, %v, want %+v", state.Accounts, err, want)
	}
	report, err := DecodeReport(strings.NewReader(`{"protocol":1,"protected":[` + protectedJSON + `]}`))
	if err != nil || !reflect.DeepEqual(report.Protected, []Protected{protected}) {
		t.Errorf("decode protected report = %+v, %v, want %+v", report.Protected, err, protected)
	}
}

// R-J2AU-QSO4, R-J3IR-4KET.
func TestDecodeBeforeProtectedMembers(t *testing.T) {
	state, err := DecodeState(strings.NewReader(`{"protocol":1,"host":"host01","version":5,"accounts":[{"slug":"acme","gid":20000,"state":"active"}],"backup":{"restores":[{"id":"op_1","account":"acme","kind":"files","path":"notes.txt","user":"","as_of":"2026-11-18T12:00:00Z"}]}}`))
	if err != nil || len(state.Accounts) != 1 || state.Backup == nil || len(state.Backup.Restores) != 1 {
		t.Fatalf("decode old state = %+v, %v", state, err)
	}
	account, restore := state.Accounts[0], state.Backup.Restores[0]
	if account.Slug != "acme" || account.GID != 20000 || account.ProtectedUID != 0 || len(account.Groups) != 0 || len(account.Programs) != 0 {
		t.Errorf("old account = %+v", account)
	}
	if restore.Path != "notes.txt" || restore.Protected {
		t.Errorf("old restore = %+v", restore)
	}
	report, err := DecodeReport(strings.NewReader(`{"protocol":1,"attempted":3,"applied":3,"seeds":[]}`))
	if err != nil || report.Applied != 3 || len(report.Protected) != 0 {
		t.Fatalf("decode old report = %+v, %v", report, err)
	}
}

// R-J12Y-D0XF, R-ISJN-OMQK.
func TestBoundProtectedFiltersAndKeepsFirstValid(t *testing.T) {
	digest := strings.Repeat("a", 64)
	input := Report{Protected: []Protected{
		{3, "disk full", []ProgramReport{
			{"ledger-viewer", digest, 7, ReasonNoGroup},
			{"Ledger", digest, 8, ""},
			{"ledger", "A" + digest[1:], 9, ""},
			{"ledger", digest, 10, "permission denied"},
			{"ledger", "", 20, ReasonNotRegular},
			{"led ger", "", 11, ""},
			{"", "", 12, ""},
			{strings.Repeat("a", 33), "", 13, ""},
			{"short-digest", digest[:63], 14, ""},
			{"non-hex", "g" + digest[1:], 15, ""},
			{"9", "", 16, ReasonNoSource},
			{"-", "", 17, ReasonOutsideHome},
		}},
		{0, ReasonTooLarge, nil},
		{3, "", []ProgramReport{{"duplicate", "", 5, ""}}},
		{2, ReasonNoGroup, []ProgramReport{{"bad_name", "", 4, ReasonNotBackedUp}}},
		{-1, ReasonFailed, nil},
	}}
	original, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	got := input.Bounded().Protected
	if len(got) != 2 || got[0].GID != 2 || got[0].Reason != ReasonNoGroup || len(got[0].Programs) != 0 || got[1].GID != 3 || got[1].Reason != ReasonFailed {
		t.Fatalf("bounded protected = %+v", got)
	}
	want := []ProgramReport{
		{"-", "", 17, ReasonOutsideHome},
		{"9", "", 16, ReasonNoSource},
		{"ledger", digest, 10, ReasonFailed},
		{"ledger-viewer", digest, 7, ReasonNoGroup},
	}
	if !reflect.DeepEqual(got[1].Programs, want) {
		t.Errorf("bounded programs = %+v, want %+v", got[1].Programs, want)
	}
	after, err := json.Marshal(input)
	if err != nil || !bytes.Equal(original, after) {
		t.Errorf("Bounded changed its input")
	}

	empty := Report{Protected: []Protected{{GID: 0}}}
	if got := empty.Bounded().Protected; len(got) != 0 {
		t.Errorf("bounded protected with no acceptable entries = %+v", got)
	}
}

// R-J12Y-D0XF.
func TestBoundProtectedCapsAndReasonCodes(t *testing.T) {
	reasons := []string{"", ReasonNoSource, ReasonNotRegular, ReasonOutsideHome, ReasonTooLarge, ReasonNoGroup, ReasonNotBackedUp, ReasonFailed}
	var input Report
	for i := 60; i > 0; i-- {
		entry := Protected{GID: int64(i), Reason: reasons[i%len(reasons)]}
		for j := 24; j >= 0; j-- {
			entry.Programs = append(entry.Programs, ProgramReport{distinctASCII(j, 32), "", int64(j + 1), reasons[j%len(reasons)]})
		}
		input.Protected = append(input.Protected, entry)
	}

	got := input.Bounded().Protected
	if len(got) != MaxProtected {
		t.Fatalf("protected count = %d, want %d", len(got), MaxProtected)
	}
	for i, entry := range got {
		index := i + 1
		if entry.GID != int64(index) || entry.Reason != reasons[index%len(reasons)] || len(entry.Programs) != MaxPrograms {
			t.Fatalf("protected[%d] = %+v", i, entry)
		}
		for j, program := range entry.Programs {
			want := ProgramReport{distinctASCII(j, 32), "", int64(j + 1), reasons[j%len(reasons)]}
			if program != want {
				t.Errorf("protected[%d].programs[%d] = %+v, want %+v", i, j, program, want)
			}
		}
	}
}
