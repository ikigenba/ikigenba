package cli_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/cli"
	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/dns"
)

const wantDNSUsage = `Usage: opsctl dns <subcommand> [options] [arguments]

Manage DNS records in the zones opsctl owns, through the configured provider.

Subcommands:
  list ZONE               print every record in ZONE, one line per value
  add NAME TYPE VALUE     add VALUE to the record NAME/TYPE, creating it if absent
  remove NAME TYPE VALUE  remove VALUE from the record NAME/TYPE; succeeds if absent
  check                   verify every configured zone is reachable and delegated
  acme-auth               certbot --manual-auth-hook: add the DNS-01 challenge record
  acme-cleanup            certbot --manual-cleanup-hook: remove the challenge record

Options (add, remove, acme-auth, acme-cleanup):
  --timeout DURATION  how long to wait for the change to be live (default 2m)
  --ttl SECONDS       TTL when add creates a record (default 900 when NAME is
                      a zone's own name, 60 below it; acme-auth uses 60)

Configuration keys:
  dns.provider  the active provider; only 'route53' is supported
  dns.zones     comma-separated NAME:ID pairs of the zones opsctl owns

NAME is mapped to a zone by longest suffix match against the zone names.
`

type dnsCall struct {
	zoneID   string
	name     string
	typ      string
	ttl      int
	value    string
	deadline time.Time
}

type fakeDNSProvider struct {
	records     map[string][]dns.Record
	recordsErr  map[string]error
	recordCalls []string
	addErr      error
	removeErr   error
	adds        []dnsCall
	removes     []dnsCall
}

type partialErrorWriter struct {
	limit  int
	output []byte
}

func (w *partialErrorWriter) Write(p []byte) (int, error) {
	n := min(w.limit, len(p))
	w.output = append(w.output, p[:n]...)
	return n, errors.New("injected output failure")
}

func (p *fakeDNSProvider) Records(_ context.Context, zoneID string) ([]dns.Record, error) {
	p.recordCalls = append(p.recordCalls, zoneID)
	if err := p.recordsErr[zoneID]; err != nil {
		return nil, err
	}
	return p.records[zoneID], nil
}

func (p *fakeDNSProvider) Add(ctx context.Context, zoneID, name, typ string, ttl int, value string) error {
	deadline, _ := ctx.Deadline()
	p.adds = append(p.adds, dnsCall{zoneID, name, typ, ttl, value, deadline})
	return p.addErr
}

func (p *fakeDNSProvider) Remove(ctx context.Context, zoneID, name, typ, value string) error {
	deadline, _ := ctx.Deadline()
	p.removes = append(p.removes, dnsCall{zoneID: zoneID, name: name, typ: typ, value: value, deadline: deadline})
	return p.removeErr
}

func TestDNSHelp(t *testing.T) {
	// R-9GLN-ZF0K
	for _, uid := range []int{0, 1000} {
		for _, help := range []string{"--help", "-h"} {
			deps, assertNoAccess := inertDeps(t, uid)
			stdout, stderr, code := invoke([]string{"dns", help}, deps)
			assertNoAccess()
			if code != 0 || stdout != wantDNSUsage || stderr != "" {
				t.Errorf("%s uid %d: exit %d stdout %q stderr %q", help, uid, code, stdout, stderr)
			}
		}
	}
}

func TestDNSMissingAndUnknownSubcommand(t *testing.T) {
	// R-LITZ-7I65
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"dns"}, "opsctl: no dns subcommand given\n\nsee 'opsctl dns --help' for usage\n"},
		{[]string{"dns", "wat"}, "opsctl: unknown dns subcommand 'wat'\n\nsee 'opsctl dns --help' for usage\n"},
	}
	for _, tc := range cases {
		stdout, stderr, code := invoke(tc.args, depsAt(t, 0))
		if code != 2 || stdout != "" || stderr != tc.want {
			t.Errorf("%q: exit %d stdout %q stderr %q, want %q", tc.args, code, stdout, stderr, tc.want)
		}
	}
}

func TestDNSCommandsOpenConfiguredStore(t *testing.T) {
	// R-WL0S-P73L
	for _, args := range [][]string{
		{"dns", "list", "example.com"},
		{"dns", "add", "a.example.com", "TXT", "v"},
		{"dns", "remove", "a.example.com", "TXT", "v"},
		{"dns", "check"},
		{"dns", "acme-auth"},
		{"dns", "acme-cleanup"},
	} {
		provider := &fakeDNSProvider{records: map[string][]dns.Record{
			"ZONE": {{Name: "example.com", Type: "SOA"}, {Name: "example.com", Type: "NS", Values: []string{"ns.example"}}},
		}}
		opened := 0
		deps := configuredDNSDeps(t, provider, "example.com")
		deps.DNS.Open = func(_ context.Context, name string) (dns.Provider, error) {
			opened++
			if name != "route53" {
				t.Errorf("provider = %q", name)
			}
			return provider, nil
		}
		deps.DNS.LookupNS = func(context.Context, string) ([]string, error) { return []string{"ns.example"}, nil }
		deps.Getenv = func(key string) string {
			if key == "CERTBOT_DOMAIN" {
				return "example.com"
			}
			return "token"
		}
		_, _, _ = invoke(args, deps)
		if opened != 1 {
			t.Errorf("%q: Env.Open calls = %d, want 1", args, opened)
		}
	}

	missing := []struct {
		want string
		seed map[string]string
	}{
		{"dns.provider not set", nil},
		{"dns.zones not set", map[string]string{dns.KeyProvider: "route53"}},
		{`dns.zones malformed: "example.com"`, map[string]string{dns.KeyProvider: "route53", dns.KeyZones: "example.com"}},
	}
	commands := [][]string{
		{"dns", "list", "example.com"},
		{"dns", "add", "a.example.com", "TXT", "v"},
		{"dns", "remove", "a.example.com", "TXT", "v"},
		{"dns", "check"},
		{"dns", "acme-auth"},
		{"dns", "acme-cleanup"},
	}
	for _, tc := range missing {
		for _, args := range commands {
			deps := depsAt(t, 0)
			for key, value := range tc.seed {
				if err := (config.Store{Root: deps.Root}).Set(key, value); err != nil {
					t.Fatal(err)
				}
			}
			deps.DNS.Open = func(context.Context, string) (dns.Provider, error) {
				t.Error("Env.Open called for incomplete configuration")
				return nil, errors.New("unexpected")
			}
			deps.Getenv = func(key string) string {
				if key == "CERTBOT_DOMAIN" {
					return "example.com"
				}
				return "token"
			}
			stdout, stderr, code := invoke(args, deps)
			want := "opsctl: " + tc.want + "\n"
			if code != 1 || stdout != "" || stderr != want {
				t.Errorf("%q open error %s: exit %d stdout %q stderr %q, want %q", args, tc.want, code, stdout, stderr, want)
			}
		}
	}
}

func TestDNSOperationsIgnoreHostNameForZoneSelection(t *testing.T) {
	// R-TM8I-II7H
	provider := &fakeDNSProvider{records: map[string][]dns.Record{
		"ZONE": {
			{Name: "ikigenba.dev", Type: "SOA"},
			{Name: "ikigenba.dev", Type: "NS", TTL: 300, Values: []string{"ns.ikigenba.dev"}},
		},
	}}
	deps := configuredDNSDeps(t, provider, "ikigenba.dev")
	store := config.Store{Root: deps.Root}
	if err := store.Set("host.name", "sbx.ikigenba.dev"); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("other.zone", "outside.invalid"); err != nil {
		t.Fatal(err)
	}
	deps.DNS.LookupNS = func(_ context.Context, zone string) ([]string, error) {
		if zone != "ikigenba.dev" {
			t.Fatalf("resolver zone = %q, want configured zone", zone)
		}
		return []string{"ns.ikigenba.dev"}, nil
	}
	deps.Getenv = func(key string) string {
		if key == "CERTBOT_DOMAIN" {
			return "ikigenba.dev"
		}
		return "hook-token"
	}

	cases := []struct {
		args       []string
		wantStdout string
	}{
		{[]string{"dns", "list", "ikigenba.dev"}, "ikigenba.dev NS 300 ns.ikigenba.dev\n"},
		{[]string{"dns", "add", "other-space.ikigenba.dev", "TXT", "add-token"}, ""},
		{[]string{"dns", "remove", "other-space.ikigenba.dev", "TXT", "remove-token"}, ""},
		{[]string{"dns", "check"}, "ikigenba.dev: ok (route53 ZONE, 1 nameservers delegated)\n"},
		{[]string{"dns", "acme-auth"}, ""},
		{[]string{"dns", "acme-cleanup"}, ""},
	}
	for _, tc := range cases {
		stdout, stderr, code := invoke(tc.args, deps)
		if code != 0 || stdout != tc.wantStdout || stderr != "" {
			t.Errorf("%q: exit %d stdout %q stderr %q, want stdout %q", tc.args, code, stdout, stderr, tc.wantStdout)
		}
	}

	if len(provider.adds) != 2 || provider.adds[0].zoneID != "ZONE" ||
		provider.adds[0].name != "other-space.ikigenba.dev" || provider.adds[1].zoneID != "ZONE" ||
		provider.adds[1].name != "_acme-challenge.ikigenba.dev" {
		t.Errorf("adds = %#v, want both names in configured root zone", provider.adds)
	}
	if len(provider.removes) != 2 || provider.removes[0].zoneID != "ZONE" ||
		provider.removes[0].name != "other-space.ikigenba.dev" || provider.removes[1].zoneID != "ZONE" ||
		provider.removes[1].name != "_acme-challenge.ikigenba.dev" {
		t.Errorf("removes = %#v, want both names in configured root zone", provider.removes)
	}

	rejectedProvider := &fakeDNSProvider{}
	rejectedDeps := configuredDNSDeps(t, rejectedProvider, "other.test")
	if err := (config.Store{Root: rejectedDeps.Root}).Set("host.name", "sbx.ikigenba.dev"); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := invoke(
		[]string{"dns", "add", "_acme-challenge.ikigenba.dev", "TXT", "token"},
		rejectedDeps,
	)
	wantErr := "opsctl: no configured zone contains '_acme-challenge.ikigenba.dev'\n\nconfigured zones: other.test\n"
	if code != 2 || stdout != "" || stderr != wantErr || len(rejectedProvider.adds) != 0 {
		t.Errorf("host-only zone: exit %d stdout %q stderr %q calls %#v", code, stdout, stderr, rejectedProvider.adds)
	}
}

func TestDNSList(t *testing.T) {
	// R-LL9R-Z1NJ
	// R-FME9-L6OR
	provider := &fakeDNSProvider{records: map[string][]dns.Record{"ZONE": {
		{Name: "z.example.com", Type: "TXT", TTL: 10, Values: []string{"second", "first value"}},
		{Name: "a.example.com", Type: "AAAA", TTL: 20, Values: []string{"::1"}},
		{Name: "a.example.com", Type: "A", TTL: 30, Values: []string{"192.0.2.1"}},
		{Name: "*.example.com", Type: "TXT", TTL: 40, Values: []string{"literal value with spaces"}},
	}}}
	deps := configuredDNSDeps(t, provider, "example.com", "other.test")
	stdout, stderr, code := invoke([]string{"dns", "list", "EXAMPLE.COM."}, deps)
	want := "*.example.com TXT 40 literal value with spaces\na.example.com A 30 192.0.2.1\na.example.com AAAA 20 ::1\nz.example.com TXT 10 first value\nz.example.com TXT 10 second\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("list: exit %d stdout %q stderr %q, want %q", code, stdout, stderr, want)
	}

	stdout, stderr, code = invoke([]string{"dns", "list", "missing.test"}, deps)
	wantErr := "opsctl: zone not configured: missing.test\n\nconfigured zones: example.com,other.test\n"
	if code != 2 || stdout != "" || stderr != wantErr {
		t.Errorf("unconfigured: exit %d stdout %q stderr %q, want %q", code, stdout, stderr, wantErr)
	}
}

func TestDNSAddAndRemove(t *testing.T) {
	// R-FTPN-VT4X
	provider := &fakeDNSProvider{}
	deps := configuredDNSDeps(t, provider, "example.com")
	start := time.Now()
	stdout, stderr, code := invoke([]string{"dns", "add", "--ttl", "45", "--timeout", "3s", "A.Example.com.", "txt", "hello"}, deps)
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("add: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	assertDNSCall(t, provider.adds, "a.example.com", 45, "hello", start.Add(3*time.Second))

	start = time.Now()
	stdout, stderr, code = invoke([]string{"dns", "remove", "--ttl", "999", "--timeout", "5s", "a.example.com", "txt", "hello"}, deps)
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("remove: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	assertDNSCall(t, provider.removes, "a.example.com", 0, "hello", start.Add(5*time.Second))

	defaultProvider := &fakeDNSProvider{}
	start = time.Now()
	stdout, stderr, code = invoke(
		[]string{"dns", "add", "default.example.com", "TXT", "value"},
		configuredDNSDeps(t, defaultProvider, "example.com"),
	)
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("default add: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	assertDNSCall(t, defaultProvider.adds, "default.example.com", 60, "value", start.Add(2*time.Minute))
}

func TestDNSAddTTLAndDeadlines(t *testing.T) {
	// R-9HTK-D6R9
	for _, tc := range []struct {
		label    string
		options  []string
		name     string
		zoneID   string
		wantName string
		wantTTL  int
		timeout  time.Duration
	}{
		{"apex", nil, "example.com", "ZONE", "example.com", 900, 2 * time.Minute},
		{"apex mixed case and dot", nil, "Example.COM.", "ZONE", "example.com", 900, 2 * time.Minute},
		{"below", nil, "www.example.com", "ZONE", "www.example.com", 60, 2 * time.Minute},
		{"wildcard", nil, "*.example.com", "ZONE", "*.example.com", 60, 2 * time.Minute},
		{"nested apex", nil, "dev.example.com", "ZONE2", "dev.example.com", 900, 2 * time.Minute},
		{"below nested", nil, "www.dev.example.com", "ZONE2", "www.dev.example.com", 60, 2 * time.Minute},
		{"apex given 300", []string{"--ttl", "300"}, "example.com", "ZONE", "example.com", 300, 2 * time.Minute},
		{"apex given 60", []string{"--ttl", "60"}, "example.com", "ZONE", "example.com", 60, 2 * time.Minute},
		{"below given 300", []string{"--ttl", "300"}, "www.example.com", "ZONE", "www.example.com", 300, 2 * time.Minute},
		{"given timeout", []string{"--timeout", "7s"}, "example.com", "ZONE", "example.com", 900, 7 * time.Second},
	} {
		t.Run(tc.label, func(t *testing.T) {
			provider := &fakeDNSProvider{}
			deps := configuredDNSDeps(t, provider, "example.com", "dev.example.com")
			args := append([]string{"dns", "add"}, tc.options...)
			start := time.Now()
			stdout, stderr, code := invoke(append(args, tc.name, "TXT", "value"), deps)
			if code != 0 || stdout != "" || stderr != "" {
				t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
			}
			assertDNSCallInZone(t, provider.adds, tc.zoneID, tc.wantName, tc.wantTTL, "value", start.Add(tc.timeout))
			if len(provider.removes) != 0 {
				t.Errorf("removes = %#v, want none", provider.removes)
			}
		})
	}

	for _, tc := range []struct {
		label   string
		options []string
		timeout time.Duration
	}{
		{"remove default timeout", nil, 2 * time.Minute},
		{"remove given timeout", []string{"--timeout", "7s"}, 7 * time.Second},
	} {
		t.Run(tc.label, func(t *testing.T) {
			provider := &fakeDNSProvider{}
			deps := configuredDNSDeps(t, provider, "example.com", "dev.example.com")
			args := append([]string{"dns", "remove"}, tc.options...)
			start := time.Now()
			stdout, stderr, code := invoke(append(args, "www.dev.example.com", "TXT", "value"), deps)
			if code != 0 || stdout != "" || stderr != "" {
				t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
			}
			assertDNSCallInZone(t, provider.removes, "ZONE2", "www.dev.example.com", 0, "value", start.Add(tc.timeout))
			if len(provider.adds) != 0 {
				t.Errorf("adds = %#v, want none", provider.adds)
			}
		})
	}
}

func TestDNSChangeUsageAndZoneErrors(t *testing.T) {
	// R-LNPK-QL4X
	// R-FL6D-7EY2
	for _, args := range [][]string{
		{"dns", "add", "name", "TXT"},
		{"dns", "remove", "name", "TXT", "value", "extra"},
		{"dns", "add", "--ttl", "0", "name", "TXT", "value"},
		{"dns", "add", "--ttl", "no", "name", "TXT", "value"},
		{"dns", "remove", "--timeout", "0s", "name", "TXT", "value"},
		{"dns", "add", "--timeout", "forever", "name", "TXT", "value"},
	} {
		stdout, stderr, code := invoke(args, configuredDNSDeps(t, &fakeDNSProvider{}, "example.com"))
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("%q: exit %d stdout %q stderr %q", args, code, stdout, stderr)
		}
	}
	stdout, stderr, code := invoke([]string{"dns", "add", "x.invalid", "TXT", "v"}, configuredDNSDeps(t, &fakeDNSProvider{}, "example.com"))
	want := "opsctl: no configured zone contains 'x.invalid'\n\nconfigured zones: example.com\n"
	if code != 2 || stdout != "" || stderr != want {
		t.Errorf("no zone: exit %d stdout %q stderr %q, want %q", code, stdout, stderr, want)
	}
}

func TestDNSChangeFailures(t *testing.T) {
	// R-LOXH-4CVM
	for _, tc := range []struct {
		subcommand string
		args       []string
	}{
		{"add", []string{"x.example.com", "TXT", "v"}},
		{"remove", []string{"x.example.com", "TXT", "v"}},
		{"acme-auth", nil},
		{"acme-cleanup", nil},
	} {
		provider := &fakeDNSProvider{
			addErr:    fmt.Errorf("waiting: %w", context.DeadlineExceeded),
			removeErr: fmt.Errorf("waiting: %w", context.DeadlineExceeded),
		}
		deps := configuredDNSDeps(t, provider, "example.com")
		deps.Getenv = func(key string) string {
			if key == "CERTBOT_DOMAIN" {
				return "example.com"
			}
			return "v"
		}
		args := append([]string{"dns", tc.subcommand, "--timeout", "7s"}, tc.args...)
		stdout, stderr, code := invoke(args, deps)
		name := "x.example.com"
		if strings.HasPrefix(tc.subcommand, "acme-") {
			name = "_acme-challenge.example.com"
		}
		want := "opsctl: change to " + name + " not confirmed within 7s\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("%s deadline: exit %d stdout %q stderr %q, want %q", tc.subcommand, code, stdout, stderr, want)
		}
	}

	for _, tc := range []struct {
		subcommand string
		args       []string
	}{
		{"add", []string{"x.example.com", "TXT", "v"}},
		{"remove", []string{"x.example.com", "TXT", "v"}},
		{"acme-auth", nil},
		{"acme-cleanup", nil},
	} {
		provider := &fakeDNSProvider{
			addErr:    errors.New("provider exploded"),
			removeErr: errors.New("provider exploded"),
		}
		deps := configuredDNSDeps(t, provider, "example.com")
		deps.Getenv = func(key string) string {
			if key == "CERTBOT_DOMAIN" {
				return "example.com"
			}
			return "v"
		}
		args := append([]string{"dns", tc.subcommand}, tc.args...)
		stdout, stderr, code := invoke(args, deps)
		if code != 1 || stdout != "" || stderr != "opsctl: provider exploded\n" {
			t.Errorf("%s provider: exit %d stdout %q stderr %q", tc.subcommand, code, stdout, stderr)
		}
	}
}

func TestDNSCheckAllZones(t *testing.T) {
	// R-F6JK-M61Q
	provider := &fakeDNSProvider{
		records: map[string][]dns.Record{
			"ZONE": {
				{Name: "example.com", Type: "SOA"},
				{Name: "example.com", Type: "NS", Values: []string{"ns1.example", "ns2.example"}},
			},
			"ZONE2": {
				{Name: "provider.test", Type: "SOA"},
				{Name: "provider.test", Type: "NS", Values: []string{"ns.provider"}},
			},
			"ZONE3": {
				{Name: "undelegated.test", Type: "SOA"},
				{Name: "undelegated.test", Type: "NS", Values: []string{"ns.expected"}},
			},
		},
		recordsErr: map[string]error{"ZONE4": errors.New("unreachable")},
	}
	deps := configuredDNSDeps(t, provider, "example.com", "wrong.test", "undelegated.test", "other.test")
	deps.DNS.LookupNS = func(_ context.Context, zone string) ([]string, error) {
		switch zone {
		case "example.com":
			return []string{"NS2.EXAMPLE.", "ns1.example"}, nil
		case "wrong.test":
			return []string{"ns.provider"}, nil
		case "undelegated.test":
			return []string{"ns.actual"}, nil
		default:
			t.Fatalf("lookup unexpected zone %q", zone)
			return nil, nil
		}
	}
	stdout, stderr, code := invoke([]string{"dns", "check"}, deps)
	want := "example.com: ok (route53 ZONE, 2 nameservers delegated)\n" +
		"wrong.test: failed: provider zone name is provider.test\n" +
		"undelegated.test: failed: nameservers not delegated\n" +
		"other.test: failed: unreachable\n"
	if code != 1 || stdout != want || stderr != "" {
		t.Errorf("check: exit %d stdout %q stderr %q, want %q", code, stdout, stderr, want)
	}
	if got := strings.Join(provider.recordCalls, ","); got != "ZONE,ZONE2,ZONE3,ZONE4" {
		t.Errorf("check order = %q, want every configured zone in order", got)
	}

	healthyProvider := &fakeDNSProvider{records: map[string][]dns.Record{
		"ZONE": {
			{Name: "example.com", Type: "SOA"},
			{Name: "example.com", Type: "NS", Values: []string{"ns1.example"}},
		},
		"ZONE2": {
			{Name: "other.test", Type: "SOA"},
			{Name: "other.test", Type: "NS", Values: []string{"ns1.other"}},
		},
	}}
	healthyDeps := configuredDNSDeps(t, healthyProvider, "example.com", "other.test")
	healthyDeps.DNS.LookupNS = func(_ context.Context, zone string) ([]string, error) {
		switch zone {
		case "example.com":
			return []string{"ns1.example"}, nil
		case "other.test":
			return []string{"ns1.other"}, nil
		default:
			t.Fatalf("lookup unexpected zone %q", zone)
			return nil, nil
		}
	}
	stdout, stderr, code = invoke([]string{"dns", "check"}, healthyDeps)
	want = "example.com: ok (route53 ZONE, 1 nameservers delegated)\n" +
		"other.test: ok (route53 ZONE2, 1 nameservers delegated)\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("healthy check: exit %d stdout %q stderr %q, want %q", code, stdout, stderr, want)
	}
}

func TestDNSCheckOutputFailure(t *testing.T) {
	// R-F6JK-M61Q
	provider := &fakeDNSProvider{records: map[string][]dns.Record{
		"ZONE": {
			{Name: "example.com", Type: "SOA"},
			{Name: "example.com", Type: "NS", Values: []string{"ns1.example"}},
		},
	}}
	deps := configuredDNSDeps(t, provider, "example.com")
	deps.DNS.LookupNS = func(context.Context, string) ([]string, error) {
		return []string{"ns1.example"}, nil
	}
	stdout := &partialErrorWriter{limit: len("example.com")}
	var stderr strings.Builder
	code := cli.Run([]string{"dns", "check"}, strings.NewReader(""), stdout, &stderr, deps)
	if code != 1 || string(stdout.output) != "example.com" || stderr.String() != "" {
		t.Errorf("output failure: exit %d stdout %q stderr %q", code, stdout.output, stderr.String())
	}
}

func TestDNSCheckRendersOneLinePerZone(t *testing.T) {
	// R-F6JK-M61Q
	provider := &fakeDNSProvider{
		records: map[string][]dns.Record{
			"ZONE": {{Name: "provider\nname", Type: "SOA"}},
		},
		recordsErr: map[string]error{"ZONE2": errors.New("resolver\nfailed\rhard")},
	}
	deps := configuredDNSDeps(t, provider, "example.com", "other.test")
	deps.DNS.LookupNS = func(context.Context, string) ([]string, error) { return nil, nil }

	stdout, stderr, code := invoke([]string{"dns", "check"}, deps)
	want := "example.com: failed: provider zone name is provider\\nname\n" +
		"other.test: failed: resolver\\nfailed\\rhard\n"
	if code != 1 || stdout != want || stderr != "" {
		t.Errorf("check: exit %d stdout %q stderr %q, want %q", code, stdout, stderr, want)
	}
	if lines := strings.Count(stdout, "\n"); lines != 2 {
		t.Errorf("check wrote %d lines for two zones: %q", lines, stdout)
	}
}

func TestDNSACMEHooks(t *testing.T) {
	// R-9T74-56HN
	// R-LSL6-9O3P
	provider := &fakeDNSProvider{}
	deps := configuredDNSDeps(t, provider, "example.com")
	deps.Getenv = func(key string) string {
		switch key {
		case "CERTBOT_DOMAIN":
			return "example.com"
		case "CERTBOT_VALIDATION":
			return "token"
		default:
			return ""
		}
	}
	for _, subcommand := range []string{"acme-auth", "acme-cleanup"} {
		stdout, stderr, code := invoke([]string{"dns", subcommand, "--ttl", "999", "--timeout", "4s"}, deps)
		if code != 0 || stdout != "" || stderr != "" {
			t.Errorf("%s: exit %d stdout %q stderr %q", subcommand, code, stdout, stderr)
		}
	}
	assertDNSCall(t, provider.adds, "_acme-challenge.example.com", 60, "token", time.Now().Add(4*time.Second))
	assertDNSCall(t, provider.removes, "_acme-challenge.example.com", 0, "token", time.Now().Add(4*time.Second))

	for _, tc := range []struct {
		subcommand, hook, domain, validation string
	}{
		{"acme-auth", "--manual-auth-hook", "", "token"},
		{"acme-auth", "--manual-auth-hook", "example.com", ""},
		{"acme-cleanup", "--manual-cleanup-hook", "", "token"},
		{"acme-cleanup", "--manual-cleanup-hook", "example.com", ""},
	} {
		deps.Getenv = func(key string) string {
			if key == "CERTBOT_DOMAIN" {
				return tc.domain
			}
			return tc.validation
		}
		stdout, stderr, code := invoke([]string{"dns", tc.subcommand}, deps)
		want := "opsctl: " + tc.subcommand + " must be run by certbot as " + tc.hook + "\n"
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("%s missing env: exit %d stdout %q stderr %q, want %q", tc.subcommand, code, stdout, stderr, want)
		}
	}
}

func TestDNSSubcommandsRequireRoot(t *testing.T) {
	// R-F8ZD-DPJ4
	for _, args := range [][]string{
		{"dns"},
		{"dns", "unknown"},
		{"dns", "list"},
		{"dns", "add"},
		{"dns", "remove"},
		{"dns", "check"},
		{"dns", "acme-auth"},
		{"dns", "acme-cleanup"},
		{"dns", "--help", "extra"},
		{"dns", "-h", "extra"},
	} {
		opened := false
		deps := depsAt(t, 1)
		deps.DNS.Open = func(context.Context, string) (dns.Provider, error) {
			opened = true
			return &fakeDNSProvider{}, nil
		}
		stdout, stderr, code := invoke(args, deps)
		if code != 3 || stdout != "" || stderr != "opsctl: must run as root\n" || opened {
			t.Errorf("%v: exit %d stdout %q stderr %q opened %v", args, code, stdout, stderr, opened)
		}
	}

	for _, help := range []string{"--help", "-h"} {
		deps, assertNoAccess := inertDeps(t, 0)
		stdout, stderr, code := invoke([]string{"dns", help, "extra"}, deps)
		assertNoAccess()
		want := "opsctl: unknown dns subcommand '" + help + "'\n\nsee 'opsctl dns --help' for usage\n"
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("%s extra as root: exit %d stdout %q stderr %q, want %q", help, code, stdout, stderr, want)
		}
	}
}

func TestDNSHookEnvironmentPrecedesConfiguration(t *testing.T) {
	// R-WM8P-2YUA
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"auth argument", []string{"dns", "acme-auth", "unexpected"}, "opsctl: dns acme-auth takes no arguments\n\nsee 'opsctl dns --help' for usage\n"},
		{"cleanup argument", []string{"dns", "acme-cleanup", "unexpected"}, "opsctl: dns acme-cleanup takes no arguments\n\nsee 'opsctl dns --help' for usage\n"},
		{"auth missing environment", []string{"dns", "acme-auth"}, "opsctl: acme-auth must be run by certbot as --manual-auth-hook\n"},
		{"cleanup missing environment", []string{"dns", "acme-cleanup"}, "opsctl: acme-cleanup must be run by certbot as --manual-cleanup-hook\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, assertNoAccess := inertDeps(t, 0)
			getenvCalls := 0
			deps.Getenv = func(string) string {
				getenvCalls++
				return ""
			}
			stdout, stderr, code := invoke(tc.args, deps)
			assertNoAccess()
			if code != 2 || stdout != "" || stderr != tc.want {
				t.Fatalf("exit %d stdout %q stderr %q, want %q", code, stdout, stderr, tc.want)
			}
			if strings.Contains(tc.name, "argument") && getenvCalls != 0 {
				t.Fatalf("Getenv called %d times before argument rejection", getenvCalls)
			}
			if strings.Contains(tc.name, "environment") && getenvCalls != 2 {
				t.Fatalf("Getenv called %d times, want both hook variables", getenvCalls)
			}
		})
	}
}

func TestDNSGrammarAndProviderFailures(t *testing.T) {
	// R-FW5G-NCMB
	for _, args := range [][]string{
		{"dns", "list"},
		{"dns", "list", "example.com", "extra"},
		{"dns", "check", "extra"},
		{"dns", "check", "--timeout", "1s"},
		{"dns", "add", "--timeout", "0s", "x.example.com", "TXT", "v"},
		{"dns", "remove", "--ttl", "0", "x.example.com", "TXT", "v"},
		{"dns", "acme-auth", "--timeout", "bad"},
		{"dns", "acme-cleanup", "--ttl", "0"},
	} {
		deps, assertNoAccess := inertDeps(t, 0)
		stdout, stderr, code := invoke(args, deps)
		assertNoAccess()
		if code != 2 || stdout != "" || stderr == "" || !strings.HasSuffix(stderr, "\n") {
			t.Errorf("%q: exit %d stdout %q stderr %q", args, code, stdout, stderr)
		}
	}

	providerFailure := configuredDNSDeps(t, &fakeDNSProvider{}, "example.com")
	providerFailure.DNS.Open = func(context.Context, string) (dns.Provider, error) {
		return nil, errors.New("provider unavailable")
	}
	stdout, stderr, code := invoke([]string{"dns", "check"}, providerFailure)
	if code != 1 || stdout != "" || stderr != "opsctl: provider unavailable\n" {
		t.Errorf("open failure: exit %d stdout %q stderr %q", code, stdout, stderr)
	}

	listFailure := configuredDNSDeps(t, &fakeDNSProvider{
		recordsErr: map[string]error{"ZONE": errors.New("listing failed")},
	}, "example.com")
	stdout, stderr, code = invoke([]string{"dns", "list", "example.com"}, listFailure)
	if code != 1 || stdout != "" || stderr != "opsctl: listing failed\n" {
		t.Errorf("list failure: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
}

func TestDNSRejectedZonesMakeNoProviderCall(t *testing.T) {
	// R-FL6D-7EY2
	for _, subcommand := range []string{"add", "remove", "acme-auth", "acme-cleanup"} {
		provider := &fakeDNSProvider{}
		deps := configuredDNSDeps(t, provider, "example.com", "other.test")
		deps.Getenv = func(key string) string {
			if key == "CERTBOT_DOMAIN" {
				return "outside.invalid"
			}
			return "token"
		}
		args := []string{"dns", subcommand}
		name := "_acme-challenge.outside.invalid"
		if subcommand == "add" || subcommand == "remove" {
			args = append(args, "outside.invalid", "TXT", "token")
			name = "outside.invalid"
		}
		stdout, stderr, code := invoke(args, deps)
		want := "opsctl: no configured zone contains '" + name + "'\n\nconfigured zones: example.com,other.test\n"
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("%s: exit %d stdout %q stderr %q, want %q", subcommand, code, stdout, stderr, want)
		}
		if len(provider.adds) != 0 || len(provider.removes) != 0 || len(provider.recordCalls) != 0 {
			t.Errorf("%s made provider calls: %#v %#v %#v", subcommand, provider.adds, provider.removes, provider.recordCalls)
		}
	}

	provider := &fakeDNSProvider{}
	deps := configuredDNSDeps(t, provider, "example.com", "other.test")
	stdout, stderr, code := invoke([]string{"dns", "list", "outside.invalid"}, deps)
	want := "opsctl: zone not configured: outside.invalid\n\nconfigured zones: example.com,other.test\n"
	if code != 2 || stdout != "" || stderr != want || len(provider.recordCalls) != 0 {
		t.Errorf("list: exit %d stdout %q stderr %q calls %v", code, stdout, stderr, provider.recordCalls)
	}
}

func TestDNSMutationOutputAndInvalidInvocationPurity(t *testing.T) {
	// R-FOU2-CQ65
	provider := &fakeDNSProvider{}
	deps := configuredDNSDeps(t, provider, "example.com")
	deps.Getenv = func(key string) string {
		if key == "CERTBOT_DOMAIN" {
			return "example.com"
		}
		return "token"
	}
	for _, args := range [][]string{
		{"dns", "add", "name.example.com", "TXT", "token"},
		{"dns", "remove", "name.example.com", "TXT", "token"},
		{"dns", "acme-auth"},
		{"dns", "acme-cleanup"},
	} {
		stdout, stderr, code := invoke(args, deps)
		if code != 0 || stdout != "" || stderr != "" {
			t.Errorf("%q: exit %d stdout %q stderr %q", args, code, stdout, stderr)
		}
	}

	for _, args := range [][]string{
		{"dns"},
		{"dns", "unknown"},
		{"dns", "add", "missing", "arguments"},
		{"dns", "acme-auth", "unexpected"},
	} {
		inert, assertNoAccess := inertDeps(t, 0)
		stdout, stderr, code := invoke(args, inert)
		assertNoAccess()
		if code != 2 || stdout != "" || stderr == "" || !strings.HasSuffix(stderr, "\n") {
			t.Errorf("%q: exit %d stdout %q stderr %q", args, code, stdout, stderr)
		}
	}
}

func configuredDNSDeps(t *testing.T, provider dns.Provider, zones ...string) cli.Deps {
	t.Helper()
	deps := depsAt(t, 0)
	store := config.Store{Root: deps.Root}
	zoneEntries := make([]string, len(zones))
	for i, zone := range zones {
		id := "ZONE"
		if i > 0 {
			id = fmt.Sprintf("ZONE%d", i+1)
		}
		zoneEntries[i] = zone + ":" + id
	}
	entries := map[string]string{dns.KeyProvider: "route53", dns.KeyZones: strings.Join(zoneEntries, ",")}
	for key, value := range entries {
		if err := store.Set(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	deps.DNS.Open = func(context.Context, string) (dns.Provider, error) { return provider, nil }
	return deps
}

func assertDNSCall(t *testing.T, calls []dnsCall, name string, ttl int, value string, wantDeadline time.Time) {
	t.Helper()
	assertDNSCallInZone(t, calls, "ZONE", name, ttl, value, wantDeadline)
}

func assertDNSCallInZone(t *testing.T, calls []dnsCall, zoneID, name string, ttl int, value string, wantDeadline time.Time) {
	t.Helper()
	if len(calls) != 1 {
		t.Fatalf("calls = %#v, want one", calls)
	}
	call := calls[0]
	if call.zoneID != zoneID || call.name != name || call.typ != "TXT" || call.ttl != ttl || call.value != value {
		t.Errorf("call = %#v, want zone %q name %q type %q ttl %d value %q", call, zoneID, name, "TXT", ttl, value)
	}
	if call.deadline.IsZero() || call.deadline.Sub(wantDeadline) > time.Second || wantDeadline.Sub(call.deadline) > time.Second {
		t.Errorf("deadline = %v, want near %v", call.deadline, wantDeadline)
	}
}
