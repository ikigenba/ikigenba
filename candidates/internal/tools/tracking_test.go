package tools_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/candidates/internal/store"
	"github.com/ikigenba/ikigenba/candidates/internal/tools"
)

func trackingDetail(t *testing.T, f *fixture, id string) (tools.Detail, map[string]json.RawMessage) {
	t.Helper()
	r := f.call("candidate", tools.CandidateArgs{Candidate: id})
	if r.IsError() {
		t.Fatal(decode(t, r))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(decode(t, r).Structured, &raw); err != nil {
		t.Fatal(err)
	}
	return decodeList[tools.Detail](t, r), raw
}

// R-42LU-BCN7 R-41DX-XKWI
func TestTrackingAnswerEncoding(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want string
	}{
		{tools.TrackingVisit{}, `{"tracking_id":"","opened":""}`},
		{tools.TrackingVisit{"chosen-id", "chosen-time"}, `{"tracking_id":"chosen-id","opened":"chosen-time"}`},
	} {
		b, err := json.Marshal(tc.v)
		if err != nil || string(b) != tc.want {
			t.Fatal(string(b), err)
		}
	}
	b, err := json.Marshal(tools.Detail{TrackingVisits: []tools.TrackingVisit{{TrackingID: "first"}, {TrackingID: "second", Opened: "at"}}, MergedIDs: []string{"b", "a"}, MergedMore: true})
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err = json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"tracking_visits": `[{"tracking_id":"first","opened":""},{"tracking_id":"second","opened":"at"}]`, "merged_ids": `["b","a"]`, "merged_more": "true"} {
		if string(raw[k]) != want {
			t.Fatal(k, string(raw[k]))
		}
	}
}

// R-43TQ-P4DW
func TestCandidateAnswersTrackingVisits(t *testing.T) {
	f := newFixture(t)
	ids := f.seed(2)
	id, survivor := ids[0], ids[1]
	empty := func(id string) {
		t.Helper()
		if got, raw := trackingDetail(t, f, id); len(got.TrackingVisits) != 0 || string(raw["tracking_visits"]) != "[]" {
			t.Fatal(string(raw["tracking_visits"]))
		}
	}
	empty(id)
	at := time.Date(2027, 1, 4, 16, 2, 41, 987, time.FixedZone("offset", 3600))
	for tracking, at := range map[string]time.Time{"trk_early": at, "trk_late": at.Add(time.Hour)} {
		if err := f.st.RecordTrackingVisit(t.Context(), id, tracking, at); err != nil {
			t.Fatal(err)
		}
	}
	want := []tools.TrackingVisit{{TrackingID: "trk_late", Opened: "2027-01-04T16:02:41Z"}, {TrackingID: "trk_early", Opened: "2027-01-04T15:02:41Z"}}
	if got, _ := trackingDetail(t, f, id); !reflect.DeepEqual(got.TrackingVisits, want) {
		t.Fatal(got.TrackingVisits)
	}
	empty(survivor)
	f.call("decide", tools.DecideArgs{Kind: store.KindMerge, Candidate: survivor, Other: id, Why: "chosen-merge"})
	empty(id)
	if got, _ := trackingDetail(t, f, survivor); !reflect.DeepEqual(got.TrackingVisits, want) {
		t.Fatal(got.TrackingVisits)
	}
}

// R-MQTY-5S9L
func TestCandidateAnswersMergedIDs(t *testing.T) {
	f := newFixture(t)
	ids := f.seed(3)
	a, b, c := ids[0], ids[1], ids[2]
	check := func(id string, want ...string) {
		t.Helper()
		slices.Sort(want)
		got, raw := trackingDetail(t, f, id)
		if _, present := raw["merged_more"]; present || got.MergedMore || !slices.Equal(got.MergedIDs, want) || len(want) == 0 && string(raw["merged_ids"]) != "[]" {
			t.Fatal(id, string(raw["merged_ids"]), want)
		}
	}
	for _, id := range ids {
		check(id)
	}
	f.call("decide", tools.DecideArgs{Kind: store.KindMerge, Candidate: b, Other: a, Why: "chosen-merge"})
	f.call("decide", tools.DecideArgs{Kind: store.KindMerge, Candidate: c, Other: b, Why: "chosen-merge"})
	check(c, a, b)
	check(b, a)
	check(a)
	if got, _ := trackingDetail(t, f, b); got.Candidate.MergedInto != c {
		t.Fatal(got.Candidate)
	}
	if err := f.d.Write(t.Context(), func(tx *sql.Tx) error {
		for i := range store.MergedIDsMax {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO candidates(id,status,merged_into,name,names,names_lower,street,city,state,zip,county,phone,email,people,class,cargo,created,updated) VALUES (?,'merged',?,'old','["old"]','old','','','','','','','','[]','','[]','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, fmt.Sprintf("cand_f%015x", i), c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want, more, err := f.st.MergedIDs(t.Context(), c)
	if err != nil || !more {
		t.Fatal(more, err)
	}
	got, raw := trackingDetail(t, f, c)
	if len(got.MergedIDs) != store.MergedIDsMax || !slices.Equal(got.MergedIDs, want) || !got.MergedMore || string(raw["merged_more"]) != "true" {
		t.Fatal(len(got.MergedIDs), got.MergedMore)
	}
}
