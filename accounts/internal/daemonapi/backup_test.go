package daemonapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/access"
	"github.com/ikigenba/ikigenba/accounts/internal/cloud"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/settings"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
	"github.com/ikigenba/ikigenba/appkit/identity"
)

const backupPartition = "aws-cn"

type backupSTS struct {
	fixtureSTS
	identityErr error
	assume      func(cloud.RoleRequest) (cloud.Credentials, error)
	calls       atomic.Int64
}

func (s *backupSTS) Identity(context.Context) (cloud.Caller, error) {
	s.calls.Add(1)
	return cloud.Caller{Account: fixtureAccount, Arn: "arn:" + backupPartition + ":iam::" + fixtureAccount + ":role/space"}, s.identityErr
}

func (s *backupSTS) AssumeRole(_ context.Context, r cloud.RoleRequest) (cloud.Credentials, error) {
	s.calls.Add(1)
	return s.assume(r)
}

func stateResponse(t *testing.T, w *httptest.ResponseRecorder) protocol.DesiredState {
	t.Helper()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != protocol.ContentJSON || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state response = %d, %v, %s", w.Code, w.Header(), w.Body)
	}
	got, err := protocol.DecodeState(bytes.NewReader(w.Body.Bytes()))
	if err != nil || got.Backup == nil {
		t.Fatalf("state response has no valid backup overlay: %v, %s", err, w.Body)
	}
	return got
}

type desiredBackup struct {
	*store.Store
	backup   *protocol.Backup
	accounts []protocol.Account
}

func (s desiredBackup) Desired(ctx context.Context, name string) (protocol.DesiredState, error) {
	state, err := s.Store.Desired(ctx, name)
	state.Backup = s.backup
	if s.accounts != nil {
		state.Accounts = s.accounts
	}
	return state, err
}

// R-8E9K-CB73, R-8FHG-Q2XS, R-OGXL-J7GO.
func TestBackupOverlayWithoutAccess(t *testing.T) {
	d, st, host := fixtureStore(t)
	ctx := t.Context()
	addBoxAccount(t, st, host.Name, "acme")
	stamps := new(requests)
	hosts := settings.SandboxHosts
	wait, tick := make(chan time.Duration, 1), make(chan time.Time, 1)
	s := server(t, Config{
		Store: st, Configured: true, Hosts: hosts, Verifier: stamps.verifier(fixtureSTS{instance: fixtureInstance}),
		After: func(d time.Duration) <-chan time.Time { wait <- d; return tick },
	})
	get := func() *httptest.ResponseRecorder {
		return invoke(s, stamps.signed(ctx, http.MethodGet, protocol.StatePath, nil))
	}
	res := get()
	before := stateResponse(t, res)
	want := desired(t, st, host.Name, s.Digest())
	want.Backup.Bucket = "hosts-test-hosts-backups"
	want.Backup.Region = "sandbox"
	want.Backup.HostPrefix = protocol.HostPrefix(host.Name, host.Seq)
	expectState(t, res, want)

	host.Version = before.Version
	pending := startPoll(t, s, stamps.signed(ctx, http.MethodGet, pollingRequest(host, s.Digest()), nil), wait)
	row := store.BackupSettings{EveryMinutes: 15, Hourly: 25, Daily: 8, Weekly: 6, Monthly: 2, WindowDays: 36, FilesStaleMinutes: 121, DatabaseStaleMinutes: 11, CheckDays: 9}
	if err := d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO backup_settings
			(scope, every_minutes, hourly, daily, weekly, monthly, window_days, files_stale_minutes, database_stale_minutes, check_days)
			VALUES ('', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.EveryMinutes, row.Hourly, row.Daily, row.Weekly, row.Monthly, row.WindowDays, row.FilesStaleMinutes, row.DatabaseStaleMinutes, row.CheckDays)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tick <- fixtureNow
	res = <-pending
	after := stateResponse(t, res)
	want.Backup.Settings = protocol.Settings(row)
	expectState(t, res, want)
	if before.Version != after.Version {
		t.Fatalf("settings changed desired version from %d to %d", before.Version, after.Version)
	}

	s.store = desiredBackup{Store: st}
	want.Backup.HostPrefix = ""
	want.Backup.Restores = nil
	expectState(t, get(), want)

	restored := &protocol.Backup{
		Host:       protocol.Credentials{SessionToken: "unexpected-host-credential"},
		Accounts:   []protocol.AccountCredentials{{Account: "acme"}},
		HostPrefix: protocol.HostPrefix(host.Name, host.Seq),
		Close:      "close-id",
		Restore:    &protocol.HostRestore{ID: "replace-id", Accounts: []protocol.RestoreAccount{{Slug: "acme"}}},
		Restores:   []protocol.RestoreRequest{{ID: "restore-id", Account: "acme"}},
	}
	s.store = desiredBackup{Store: st, backup: restored}
	want.Backup.HostPrefix = restored.HostPrefix
	want.Backup.Close = restored.Close
	want.Backup.Restore = restored.Restore
	want.Backup.Restores = restored.Restores
	expectState(t, get(), want)
}

// R-U80D-466N.
func TestBackupCredentialsFollowActiveRemovedAndRestoringAccounts(t *testing.T) {
	_, st, host := fixtureStore(t)
	ctx := t.Context()
	for _, slug := range []string{"bravo", "acme"} {
		addBoxAccount(t, st, host.Name, slug)
	}
	owner := identity.Caller{UserID: "owner"}
	if _, _, _, err := st.RemoveAccount(ctx, "bravo", owner); err != nil {
		t.Fatal(err)
	}
	hosts := settings.SandboxHosts
	fake := &backupSTS{assume: func(r cloud.RoleRequest) (cloud.Credentials, error) {
		return cloud.Credentials{AccessKeyID: r.SessionName, SecretAccessKey: "test-secret", SessionToken: r.Policy, Expires: fixtureNow.Add(time.Hour)}, nil
	}}
	acc := access.New(access.Config{STS: fake, Hosts: hosts, Now: func() time.Time { return fixtureNow }})
	stamps := new(requests)
	s := server(t, Config{Store: st, Configured: true, Hosts: hosts, Access: acc, Verifier: stamps.verifier(fixtureSTS{instance: fixtureInstance})})
	get := func() protocol.DesiredState {
		return stateResponse(t, invoke(s, stamps.signed(ctx, http.MethodGet, protocol.StatePath, nil)))
	}
	grant := func(slug, prefix string) protocol.Credentials {
		return protocol.Credentials{AccessKeyID: access.SessionName(host.Name, slug), SecretAccessKey: "test-secret",
			SessionToken: access.Policy(hosts.BackupBucket(), backupPartition, prefix), Expires: fixtureNow.Add(time.Hour)}
	}
	check := func(b *protocol.Backup, slugs ...string) {
		t.Helper()
		if b.Host != grant("", b.HostPrefix) {
			t.Fatal("wrong host credentials")
		}
		if len(b.Accounts) != len(slugs) {
			t.Fatalf("got %d account credential sets, want %d", len(b.Accounts), len(slugs))
		}
		for i, slug := range slugs {
			want := protocol.AccountCredentials{Account: slug, Credentials: grant(slug, protocol.AccountPrefix(slug))}
			if b.Accounts[i] != want {
				t.Errorf("credential set %d: wrong account or credentials for %q", i, slug)
			}
		}
	}
	running := get()
	if len(running.Accounts) != 2 || running.Accounts[0].Slug != "acme" || running.Accounts[0].State != protocol.AccountActive ||
		running.Accounts[1].Slug != "bravo" || running.Accounts[1].State != protocol.AccountRemoved {
		t.Fatalf("fixture did not expose the active and removed accounts: %+v", running.Accounts)
	}
	check(running.Backup, "acme", "bravo")

	_, replace, _, err := st.ReplaceHost(ctx, host.Name, store.ReplaceBackup, store.Target{}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Retire(ctx, replace.ID); err != nil {
		t.Fatal(err)
	}
	restoring := get()
	if len(restoring.Accounts) != 0 || restoring.Backup.Restore == nil || restoring.Backup.Restore.ID != replace.ID ||
		len(restoring.Backup.Restore.Accounts) != 1 || restoring.Backup.Restore.Accounts[0].Slug != "acme" {
		t.Fatalf("state did not expose the retired host's restore: %+v", restoring.Backup.Restore)
	}
	check(restoring.Backup, "acme")

	// The production store withholds ordinary accounts during a whole-host restore.
	// Supply both lists at the store seam to exercise their union.
	combined := *restoring.Backup
	combined.HostPrefix = protocol.HostPrefix(host.Name, host.Seq+1)
	combined.Restore = &protocol.HostRestore{ID: replace.ID, Accounts: []protocol.RestoreAccount{{Slug: "acme"}, {Slug: "aardvark"}}}
	s.store = desiredBackup{Store: st, backup: &combined, accounts: []protocol.Account{
		running.Accounts[1], running.Accounts[0], {Slug: "zebra", State: "other"},
	}}
	overlap := get().Backup
	if overlap.HostPrefix != combined.HostPrefix {
		t.Fatalf("host prefix = %q, want %q", overlap.HostPrefix, combined.HostPrefix)
	}
	check(overlap, "aardvark", "acme", "bravo")
}

// R-GD3T-4WKA.
func TestBackupCredentialFailuresDoNotFailState(t *testing.T) {
	errSTS := errors.New("test STS error")
	grant := protocol.Credentials{AccessKeyID: "test-id", SecretAccessKey: "test-secret", SessionToken: "test-token", Expires: fixtureNow.Add(time.Hour)}
	toCloud := func(c protocol.Credentials) cloud.Credentials {
		return cloud.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken, Expires: c.Expires}
	}
	for _, tt := range []struct {
		name          string
		identityErr   error
		failSlug      string
		failOnReissue bool
		token         string
		want          [3]protocol.Credentials // host, acme, bravo
	}{
		{name: "one role fails", failSlug: "bravo", want: [3]protocol.Credentials{grant, grant, {}}},
		{name: "cached set survives failed renewal", failSlug: "acme", failOnReissue: true, want: [3]protocol.Credentials{grant, grant, grant}},
		{name: "identity fails", identityErr: errSTS},
		{name: "raw token too large", token: strings.Repeat("x", MaxCredentialBytes)},
		{name: "escaped token too large", token: strings.Repeat(`"`, 1500)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, st, host := fixtureStore(t)
			addBoxAccount(t, st, host.Name, "acme")
			addBoxAccount(t, st, host.Name, "bravo")
			stamps := new(requests)
			var elapsed atomic.Int64
			now := func() time.Time { return fixtureNow.Add(time.Duration(elapsed.Load())) }
			failedRenewals := new(atomic.Int64)
			hosts := settings.SandboxHosts
			fake := &backupSTS{identityErr: tt.identityErr, assume: func(r cloud.RoleRequest) (cloud.Credentials, error) {
				if tt.failSlug != "" && strings.Contains(r.Policy, protocol.AccountPrefix(tt.failSlug)) && (!tt.failOnReissue || now().After(fixtureNow)) {
					failedRenewals.Add(1)
					return cloud.Credentials{}, errSTS
				}
				response := grant
				if tt.token != "" {
					response.SessionToken = tt.token
				}
				return toCloud(response), nil
			}}
			acc := access.New(access.Config{STS: fake, Hosts: hosts, Now: now})
			s := server(t, Config{Store: st, Configured: true, Hosts: hosts, Access: acc, Verifier: stamps.verifier(fixtureSTS{instance: fixtureInstance})})
			check := func() {
				t.Helper()
				state := stateResponse(t, invoke(s, stamps.signed(t.Context(), http.MethodGet, protocol.StatePath, nil)))
				b := state.Backup
				if len(b.Accounts) != 2 || b.Accounts[0].Account != "acme" || b.Accounts[1].Account != "bravo" {
					t.Fatalf("missing account entries: %+v", b.Accounts)
				}
				if got := ([3]protocol.Credentials{b.Host, b.Accounts[0].Credentials, b.Accounts[1].Credentials}); got != tt.want {
					t.Fatal("unexpected credentials after STS response")
				}
			}
			check()
			if tt.failOnReissue {
				elapsed.Store(int64(20 * time.Minute))
				check()
				if failedRenewals.Load() != 1 {
					t.Fatal("expected one failed renewal")
				}
			}
		})
	}
}

// R-OKLA-OIOR.
func TestBackupSettingsFailurePrecedesIssuance(t *testing.T) {
	d, st, _ := fixtureStore(t)
	ctx := t.Context()
	if err := d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DROP TABLE backup_settings")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stamps := new(requests)
	fake := new(backupSTS)
	s := server(t, Config{Store: st, Configured: true, Verifier: stamps.verifier(fixtureSTS{instance: fixtureInstance}), Access: access.New(access.Config{STS: fake})})
	expectError(t, invoke(s, stamps.signed(ctx, http.MethodGet, protocol.StatePath, nil)), http.StatusServiceUnavailable, store.Unreachable)
	if fake.calls.Load() != 0 {
		t.Fatal("backup settings failure made an STS request")
	}
}

// R-LA4A-HIQ2, R-ON13-G265.
func TestBackupCredentialsStayInSuccessfulStateBodies(t *testing.T) {
	const hostSecret, hostToken = "test-host-only-secret", "test-host-only-token"
	const accountSecret, accountToken = "test-account-only-secret", "test-account-only-token"
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })

	d, st, host := fixtureStore(t)
	ctx := t.Context()
	const slug = "acme"
	addBoxAccount(t, st, host.Name, slug)
	host, err := st.Host(ctx, host.Name)
	if err != nil {
		t.Fatal(err)
	}
	stamps := new(requests)
	writer, capture := recorder(t)
	after := make(chan time.Duration, 1)
	fake := &backupSTS{assume: func(req cloud.RoleRequest) (cloud.Credentials, error) {
		cred := cloud.Credentials{AccessKeyID: "test-id", SecretAccessKey: hostSecret, SessionToken: hostToken, Expires: fixtureNow.Add(time.Hour)}
		if req.SessionName == access.SessionName(host.Name, slug) {
			cred.SecretAccessKey, cred.SessionToken = accountSecret, accountToken
		}
		return cred, nil
	}}
	s := server(t, Config{
		Store: st, Configured: true, Verifier: stamps.verifier(fixtureSTS{instance: fixtureInstance}), Telemetry: writer,
		Access: access.New(access.Config{STS: fake, Now: func() time.Time { return fixtureNow }}),
		After:  func(delay time.Duration) <-chan time.Time { after <- delay; return nil },
	})
	state := func(path string) *httptest.ResponseRecorder {
		return invoke(s, stamps.signed(ctx, http.MethodGet, path, nil))
	}
	poll := pollingRequest(host, "")
	pending := startPoll(t, s, stamps.signed(ctx, http.MethodGet, poll, nil), after)
	s.Stop()
	success := []*httptest.ResponseRecorder{<-pending, state(protocol.StatePath)}
	for _, res := range success {
		b := stateResponse(t, res).Backup
		if b.Host.SecretAccessKey != hostSecret || b.Host.SessionToken != hostToken ||
			len(b.Accounts) != 1 || b.Accounts[0].Account != slug ||
			b.Accounts[0].Credentials.SecretAccessKey != accountSecret || b.Accounts[0].Credentials.SessionToken != accountToken {
			t.Fatal("successful state omitted the host or account backup grant")
		}
	}
	busy := state(poll)
	expectError(t, busy, http.StatusServiceUnavailable, Busy)
	report := invoke(s, stamps.signed(ctx, http.MethodPost, protocol.ReportPath,
		strings.NewReader(fmt.Sprintf(`{"protocol":%d,"attempted":%d,"error":"test failure"}`, protocol.Version, host.Version))))
	if report.Code != http.StatusNoContent {
		t.Fatalf("report status = %d, body = %s", report.Code, report.Body)
	}
	d.SetFailing(true)
	failed := state(protocol.StatePath)
	expectError(t, failed, http.StatusServiceUnavailable, store.Unreachable)
	if err := writer.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	events := capture.Events()
	if len(events) == 0 {
		t.Fatal("report did not produce an event")
	}
	reject := func(label, content string) {
		t.Helper()
		for _, marker := range []string{hostSecret, hostToken, accountSecret, accountToken} {
			if strings.Contains(content, marker) {
				t.Errorf("%s contains a backup credential", label)
			}
		}
	}
	other := []*httptest.ResponseRecorder{busy, report, failed}
	for _, res := range slices.Concat(success, other) {
		wire := res.Result()
		reject("response headers", fmt.Sprint(wire.Header))
		reject("response trailers", fmt.Sprint(wire.Trailer))
	}
	for _, res := range other {
		reject("response body", res.Body.String())
	}
	reject("event trail", fmt.Sprint(events))
	reject("standard logger", logs.String())
}

// R-4P4O-GNL0.
func TestLargestStateAnswerFitsWireBudget(t *testing.T) {
	_, st, host := fixtureStore(t)
	ctx := t.Context()
	owner := identity.Caller{UserID: "owner"}
	slugs := make([]string, valid.MaxAccountsPerHost)
	for i := range slugs {
		slugs[i] = fmt.Sprintf("a%028d", i)
		if err := valid.NewSlug(slugs[i]); err != nil {
			t.Fatal(err)
		}
		addBoxAccount(t, st, host.Name, slugs[i])
	}
	keys := make([]store.Key, valid.MaxKeysPerUser)
	for i := range keys {
		keys[i] = boxKey(t, i)
		keys[i].Line = strings.ReplaceAll(keys[i].Line, "<", `"`)
		if _, err := valid.ParseKey(keys[i].Line); err != nil || len(keys[i].Line) != valid.MaxKeyBytes {
			t.Fatalf("worst-case key has length %d, validation %v", len(keys[i].Line), err)
		}
	}
	members := make(map[string][]string, len(slugs))
	for i := range valid.MaxUsersPerHost {
		slug, name := slugs[i%len(slugs)], fmt.Sprintf("u%031d", i)
		members[slug] = append(members[slug], name)
		if err := valid.Name(name); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddUser(ctx, slug, name, keys[0], owner); err != nil {
			t.Fatal(err)
		}
		for _, key := range keys[1:] {
			if _, err := st.AddKey(ctx, slug, name, key); err != nil {
				t.Fatal(err)
			}
		}
	}
	protected := make(map[string]protectedBudgetFixture, len(slugs))
	for _, slug := range slugs {
		protected[slug] = fillProtectedBudget(t, st, slug, members[slug])
	}
	allowlist := make([]string, valid.MaxAllowlistPerHost)
	for i := range allowlist {
		allowlist[i] = fmt.Sprintf("1234:5678:9abc:def0:1234:5678:9abc:%04x/127", 0x1000+2*i)
		if _, err := st.Allow(ctx, host.Name, allowlist[i]); err != nil {
			t.Fatal(err)
		}
	}
	unbans := make([]string, valid.MaxUnbansPerHost)
	for i := range unbans {
		unbans[i] = fmt.Sprintf("1234:5678:9abc:def0:1234:5678:9abc:%04x", 0x2000+i)
		if _, err := st.Unban(ctx, host.Name, unbans[i]); err != nil {
			t.Fatal(err)
		}
	}
	asOf := fixtureNow.Add(-time.Hour)
	report := protocol.Report{Protocol: protocol.Version}
	for _, slug := range slugs[:valid.MaxRestoresPerHost] {
		report.Backups = append(report.Backups, protocol.AccountBackup{Account: slug, Snapshots: []int64{asOf.Unix()}})
	}
	if _, err := st.RecordReport(ctx, host.Name, report, fixtureNow); err != nil {
		t.Fatal(err)
	}
	path := strings.Repeat(`"`, (valid.MaxRestorePath-2)/2)
	encodedPath, err := json.Marshal(path)
	if err != nil || len(encodedPath) != valid.MaxRestorePath || valid.RestorePath(path) != nil {
		t.Fatalf("worst-case restore path has encoded length %d, marshal error %v", len(encodedPath), err)
	}
	restores := make(map[string]protocol.RestoreRequest, valid.MaxRestoresPerHost)
	for i, slug := range slugs[:valid.MaxRestoresPerHost] {
		user := fmt.Sprintf("u%031d", i)
		r, _, err := st.RequestRestore(ctx, store.RestoreRequest{Account: slug, Kind: protocol.RestoreFiles, Path: path, User: user, AsOf: asOf}, owner)
		if err != nil {
			t.Fatal(err)
		}
		restores[r.ID] = protocol.RestoreRequest{ID: r.ID, Account: slug, Kind: protocol.RestoreFiles, Path: path, User: user, AsOf: asOf}
	}
	_, closeOp, err := st.CloseHost(ctx, host.Name, owner)
	if err != nil {
		t.Fatal(err)
	}
	templateURL := "https://" + strings.Repeat("a", 504)
	templateRef := strings.Repeat("a", valid.MaxTemplateRef)
	if _, changed, err := st.SetTemplateSettings(ctx, &templateURL, &templateRef); err != nil || !changed {
		t.Fatalf("set the largest template setting: changed %t, error %v", changed, err)
	}
	grant := cloud.Credentials{
		AccessKeyID: strings.Repeat("A", 40), SecretAccessKey: strings.Repeat("B", 40),
		SessionToken: strings.Repeat(`"`, (MaxCredentialBytes-2*40-6)/2), Expires: fixtureNow.Add(time.Hour),
	}
	var n int
	for _, value := range []string{grant.AccessKeyID, grant.SecretAccessKey, grant.SessionToken} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		n += len(raw)
	}
	if n != MaxCredentialBytes {
		t.Fatalf("worst-case credentials use %d bytes, want %d", n, MaxCredentialBytes)
	}
	fake := &backupSTS{assume: func(cloud.RoleRequest) (cloud.Credentials, error) { return grant, nil }}
	domain := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	stamps := new(requests)
	hosts := settings.SandboxHosts
	s := server(t, Config{
		Store: st, Configured: true, Verifier: stamps.verifier(fixtureSTS{instance: fixtureInstance}), Domain: domain, Hosts: hosts,
		Access: access.New(access.Config{STS: fake, Hosts: hosts, Now: func() time.Time { return fixtureNow }}),
	})
	res := invoke(s, stamps.signed(ctx, http.MethodGet, protocol.StatePath, nil))
	t.Logf("state body: %d bytes of %d", res.Body.Len(), protocol.MaxStateBytes)
	if res.Body.Len() > protocol.MaxStateBytes {
		t.Fatalf("state body has %d bytes, maximum %d", res.Body.Len(), protocol.MaxStateBytes)
	}
	state := stateResponse(t, res)
	b := state.Backup
	if state.Domain != domain || state.TemplateURL != templateURL || state.TemplateRef != templateRef ||
		len(state.Accounts) != valid.MaxAccountsPerHost || len(state.Users) != valid.MaxUsersPerHost ||
		!slices.Equal(state.Allowlist, allowlist) || !slices.Equal(state.Unban, unbans) ||
		b.Close != closeOp.ID || len(b.Restores) != valid.MaxRestoresPerHost {
		t.Fatal("state did not carry the full worst-case fixture")
	}
	for _, got := range b.Restores {
		if want, ok := restores[got.ID]; !ok || got != want {
			t.Fatalf("state restore %q lost boundary-sized request data", got.ID)
		}
		delete(restores, got.ID)
	}
	wantKeys := make([]string, 0, len(keys))
	for _, key := range keys {
		wantKeys = append(wantKeys, key.Line)
	}
	slices.Sort(wantKeys)
	for i, user := range state.Users {
		if user.Name != fmt.Sprintf("u%031d", i) || user.Account != slugs[i%len(slugs)] {
			t.Fatalf("state user %q lost boundary-sized account or user name", user.Name)
		}
		gotKeys := slices.Clone(user.Keys)
		slices.Sort(gotKeys)
		if !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("state user %q did not carry each boundary-sized key", user.Name)
		}
	}
	wantGrant := protocol.Credentials{AccessKeyID: grant.AccessKeyID, SecretAccessKey: grant.SecretAccessKey, SessionToken: grant.SessionToken, Expires: grant.Expires}
	if b.Host != wantGrant || len(b.Accounts) != len(slugs) {
		t.Fatal("state did not carry the host and accounts' boundary-size backup grants")
	}
	for i, entry := range b.Accounts {
		a := state.Accounts[i]
		if a.Slug != slugs[i] || a.State != protocol.AccountActive || entry.Account != slugs[i] || entry.Credentials != wantGrant {
			t.Fatalf("state did not carry the boundary-size grant for %q", slugs[i])
		}
		assertProtectedBudget(t, a, protected[a.Slug], members[a.Slug])
	}
}

type protectedBudgetFixture struct {
	admin  int64
	path   string
	data   string
	groups []string
}

func fillProtectedBudget(t *testing.T, st *store.Store, slug string, members []string) protectedBudgetFixture {
	t.Helper()
	ctx := t.Context()
	actor := members[0]
	admin, _, err := st.SetAdmin(ctx, slug, actor, true)
	if err != nil {
		t.Fatal(err)
	}
	const data = "dddddddddddddddddddddddddddddddd"
	// The home prefix uses an odd number of bytes. A separator between two
	// quote-only components lets the JSON string reach the even limit exactly.
	home := "/home/" + actor + "/"
	quotes := (valid.MaxSourcePath - len(home) - 1 - 2) / 2 // separator and JSON delimiters
	source := home + strings.Repeat(`"`, quotes-1) + `/"`
	encoded, err := json.Marshal(source)
	if err != nil || len(encoded) != valid.MaxSourcePath || valid.SourcePath(actor, source) != nil {
		t.Fatalf("worst-case source path has encoded length %d, marshal error %v", len(encoded), err)
	}
	var want protectedBudgetFixture
	want.admin, want.path, want.data = admin.UID, source, data
	// Two-byte names allow each group to reach 32 bytes and all 40 groups to
	// use distinct names in the account's shared user and group namespace.
	for i := range store.MaxHandGroups {
		group, err := st.CreateGroupAs(ctx, actor, fmt.Sprintf("%02d", i))
		if err != nil {
			t.Fatal(err)
		}
		want.groups = append(want.groups, group.Name)
	}
	for i := range protocol.MaxPrograms {
		program, err := st.InstallProgramAs(ctx, actor, fmt.Sprintf("%02d", store.MaxHandGroups+i), data, source)
		if err != nil {
			t.Fatal(err)
		}
		want.groups = append(want.groups, program.Group)
	}
	for _, group := range want.groups {
		for _, user := range members {
			if _, err := st.AddGroupMemberAs(ctx, actor, group, user); err != nil {
				t.Fatal(err)
			}
		}
	}
	return want
}

func assertProtectedBudget(t *testing.T, account protocol.Account, want protectedBudgetFixture, users []string) {
	t.Helper()
	if account.ProtectedUID == 0 || len(account.Groups) != len(want.groups) || len(account.Programs) != protocol.MaxPrograms {
		t.Fatalf("%q did not carry every boundary-sized group and program: uid %d, groups %d, programs %d",
			account.Slug, account.ProtectedUID, len(account.Groups), len(account.Programs))
	}
	for i, group := range account.Groups {
		if group.Name != want.groups[i] || len(group.Name) != 32 || !slices.Equal(group.Members, users) {
			t.Fatalf("%q did not carry group %q with all members", account.Slug, want.groups[i])
		}
	}
	for i, program := range account.Programs {
		group := want.groups[store.MaxHandGroups+i]
		if program.Name != strings.TrimPrefix(group, account.Slug+"_") || program.Group != group ||
			program.Data != want.data || program.SourceUID != want.admin || program.SourcePath != want.path ||
			program.State != protocol.ProgramInstalling {
			t.Fatalf("%q did not carry the full boundary-sized install for %s", account.Slug, program.Name)
		}
	}
}
