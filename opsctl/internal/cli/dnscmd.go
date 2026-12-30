package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/opsctl/internal/config"
	"github.com/ikigenba/ikigenba/opsctl/internal/dns"
)

const dnsUsage = `Usage: opsctl dns <subcommand> [options] [arguments]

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

func runDNS(args []string, stdout, stderr io.Writer, deps Deps) exitCode {
	if len(args) == 1 && isCommandHelp(args) {
		return writeOut(stdout, dnsUsage)
	}
	if code := requireRoot(deps, stderr); code != exitOK {
		return code
	}
	if len(args) == 0 {
		return writeDNSUsageError(stderr, "no dns subcommand given")
	}

	invocation, code := prepareDNSInvocation(args[0], args[1:], stderr, deps)
	if code != exitOK {
		return code
	}

	client, providerName, err := openDNSClient(deps)
	if err != nil {
		return dnsOpenError(stderr, err)
	}
	return dispatchDNSInvocation(invocation, stdout, stderr, client, providerName)
}

func openDNSClient(deps Deps) (*dns.Client, string, error) {
	store := config.Store{Root: deps.Root}
	providerName := ""
	dnsEnv := deps.DNS
	if dnsEnv.Open != nil {
		open := dnsEnv.Open
		dnsEnv.Open = func(ctx context.Context, provider string) (dns.Provider, error) {
			providerName = provider
			return open(ctx, provider)
		}
	}
	client, err := dns.Open(context.Background(), store, dnsEnv)
	return client, providerName, err
}

func dispatchDNSInvocation(invocation dnsInvocation, stdout, stderr io.Writer, client *dns.Client, providerName string) exitCode {
	switch invocation.name {
	case "list":
		return dnsList(invocation.zone, stdout, stderr, client)
	case "add":
		return executeDNSChange(stderr, client, invocation.change, true)
	case "remove":
		return executeDNSChange(stderr, client, invocation.change, false)
	case "check":
		return dnsCheck(stdout, client, providerName)
	case "acme-auth":
		return executeDNSACME(stderr, client, invocation.acme, true)
	case "acme-cleanup":
		return executeDNSACME(stderr, client, invocation.acme, false)
	default:
		panic("unreachable dns subcommand")
	}
}

type dnsInvocation struct {
	name   string
	zone   string
	change dnsChangeRequest
	acme   dnsACMERequest
}

func prepareDNSInvocation(name string, args []string, stderr io.Writer, deps Deps) (dnsInvocation, exitCode) {
	invocation := dnsInvocation{name: name}
	switch name {
	case "list":
		if len(args) != 1 {
			return dnsInvocation{}, writeDNSUsageError(stderr, "dns list requires ZONE")
		}
		invocation.zone = args[0]
	case "add":
		request, code := parseDNSChange(args, stderr, true)
		if code != exitOK {
			return dnsInvocation{}, code
		}
		invocation.change = request
	case "remove":
		request, code := parseDNSChange(args, stderr, false)
		if code != exitOK {
			return dnsInvocation{}, code
		}
		invocation.change = request
	case "check":
		if len(args) != 0 {
			return dnsInvocation{}, writeDNSUsageError(stderr, "dns check takes no arguments")
		}
	case "acme-auth":
		request, code := parseDNSACME(args, stderr, deps, true)
		if code != exitOK {
			return dnsInvocation{}, code
		}
		invocation.acme = request
	case "acme-cleanup":
		request, code := parseDNSACME(args, stderr, deps, false)
		if code != exitOK {
			return dnsInvocation{}, code
		}
		invocation.acme = request
	default:
		return dnsInvocation{}, writeDNSUsageError(stderr, "unknown dns subcommand '"+diagnosticArg(name)+"'")
	}
	return invocation, exitOK
}

func writeDNSUsageError(stderr io.Writer, message string) exitCode {
	_, _ = io.WriteString(stderr, "opsctl: "+message+"\n\nsee 'opsctl dns --help' for usage\n")
	return exitUsage
}

func dnsOpenError(stderr io.Writer, err error) exitCode {
	if errors.Is(err, dns.ErrNotConfigured) {
		writeDiagnostic(stderr, err)
		return exitFail
	}
	return dnsError(stderr, err)
}

func dnsError(stderr io.Writer, err error) exitCode {
	writeDiagnostic(stderr, err)
	return exitFail
}

type dnsRecordLine struct {
	name  string
	typ   string
	ttl   int
	value string
}

func dnsList(name string, stdout, stderr io.Writer, client *dns.Client) exitCode {
	zone, ok := configuredZone(client.Zones, name)
	if !ok {
		return dnsListNoZone(stderr, name, client.Zones)
	}
	records, err := client.Records(context.Background(), zone)
	if err != nil {
		return dnsError(stderr, err)
	}
	return writeDNSRecordLines(stdout, flattenAndSortDNSRecords(records))
}

func flattenAndSortDNSRecords(records []dns.Record) []dnsRecordLine {
	var lines []dnsRecordLine
	for _, record := range records {
		for _, value := range record.Values {
			lines = append(lines, dnsRecordLine{record.Name, record.Type, record.TTL, value})
		}
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].name != lines[j].name {
			return lines[i].name < lines[j].name
		}
		if lines[i].typ != lines[j].typ {
			return lines[i].typ < lines[j].typ
		}
		return lines[i].value < lines[j].value
	})
	return lines
}

func writeDNSRecordLines(stdout io.Writer, lines []dnsRecordLine) exitCode {
	var output strings.Builder
	for _, item := range lines {
		_, _ = fmt.Fprintf(&output, "%s %s %d %s\n", item.name, item.typ, item.ttl, item.value)
	}
	return writeOut(stdout, output.String())
}

func configuredZone(zones []dns.Zone, name string) (dns.Zone, bool) {
	normalized := strings.ToLower(strings.TrimSuffix(name, "."))
	for _, zone := range zones {
		if zone.Name == normalized {
			return zone, true
		}
	}
	return dns.Zone{}, false
}

func dnsNoZone(stderr io.Writer, name string, zones []dns.Zone) exitCode {
	names := make([]string, len(zones))
	for i, zone := range zones {
		names[i] = zone.Name
	}
	_, _ = fmt.Fprintf(stderr, "opsctl: no configured zone contains '%s'\n\nconfigured zones: %s\n",
		diagnosticArg(name), strings.Join(names, ","))
	return exitUsage
}

func dnsListNoZone(stderr io.Writer, name string, zones []dns.Zone) exitCode {
	names := make([]string, len(zones))
	for i, zone := range zones {
		names[i] = zone.Name
	}
	_, _ = fmt.Fprintf(stderr, "opsctl: zone not configured: %s\n\nconfigured zones: %s\n",
		diagnosticArg(name), strings.Join(names, ","))
	return exitUsage
}

type dnsTimeout struct {
	duration time.Duration
	label    string
}

func (v *dnsTimeout) String() string {
	if v.label == "" {
		return "2m"
	}
	return v.label
}

func (v *dnsTimeout) Set(raw string) error {
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		return errors.New("timeout must be a positive duration")
	}
	v.duration = duration
	v.label = raw
	return nil
}

// The TTLs a new record gets, by the owner's rule for every record in our
// zones, whichever program writes it: one for a zone's own name, one for any
// name below it, a wildcard included. dns add follows it because other programs
// write into the same zones.
const (
	dnsApexTTL  = 900
	dnsBelowTTL = 60
)

func defaultDNSTTL(zone dns.Zone, name string) int {
	if normaliseInitName(name) == zone.Name {
		return dnsApexTTL
	}
	return dnsBelowTTL
}

type dnsChangeRequest struct {
	name     string
	typ      string
	value    string
	ttl      int
	ttlGiven bool
	timeout  dnsTimeout
}

func parseDNSChange(args []string, stderr io.Writer, add bool) (dnsChangeRequest, exitCode) {
	name := "remove"
	if add {
		name = "add"
	}
	fs := flag.NewFlagSet("opsctl dns "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	timeout := dnsTimeout{duration: 2 * time.Minute, label: "2m"}
	fs.Var(&timeout, "timeout", "")
	var ttl int
	fs.IntVar(&ttl, "ttl", 0, "")
	if err := fs.Parse(args); err != nil {
		return dnsChangeRequest{}, writeDNSUsageError(stderr, "invalid dns "+name+" options")
	}
	ttlGiven := dnsFlagGiven(fs, "ttl")
	if ttlGiven && ttl <= 0 {
		return dnsChangeRequest{}, writeDNSUsageError(stderr, "--ttl must be a positive integer")
	}
	positionals := fs.Args()
	if len(positionals) != 3 {
		return dnsChangeRequest{}, writeDNSUsageError(stderr, "dns "+name+" requires NAME TYPE VALUE")
	}
	return dnsChangeRequest{
		name: positionals[0], typ: positionals[1], value: positionals[2],
		ttl: ttl, ttlGiven: ttlGiven, timeout: timeout,
	}, exitOK
}

func dnsFlagGiven(fs *flag.FlagSet, name string) bool {
	given := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			given = true
		}
	})
	return given
}

func selectDNSZone(stderr io.Writer, client *dns.Client, name string) (dns.Zone, exitCode) {
	zone, err := client.ZoneFor(name)
	if err != nil {
		if errors.Is(err, dns.ErrNoZone) {
			return dns.Zone{}, dnsNoZone(stderr, name, client.Zones)
		}
		return dns.Zone{}, dnsError(stderr, err)
	}
	return zone, exitOK
}

func executeDNSChange(stderr io.Writer, client *dns.Client, request dnsChangeRequest, add bool) exitCode {
	zone, code := selectDNSZone(stderr, client, request.name)
	if code != exitOK {
		return code
	}
	if !request.ttlGiven {
		request.ttl = defaultDNSTTL(zone, request.name)
	}
	return applyDNSChange(stderr, client, request, add)
}

func applyDNSChange(stderr io.Writer, client *dns.Client, request dnsChangeRequest, add bool) exitCode {
	ctx, cancel := context.WithTimeout(context.Background(), request.timeout.duration)
	defer cancel()
	var err error
	if add {
		err = client.Add(ctx, request.name, request.typ, request.ttl, request.value)
	} else {
		err = client.Remove(ctx, request.name, request.typ, request.value)
	}
	return dnsChangeResult(stderr, err, request.name, request.timeout.label)
}

func dnsChangeResult(stderr io.Writer, err error, name, timeout string) exitCode {
	if err == nil {
		return exitOK
	}
	if errors.Is(err, context.DeadlineExceeded) {
		_, _ = fmt.Fprintf(stderr, "opsctl: change to %s not confirmed within %s\n",
			diagnosticArg(name), diagnosticArg(timeout))
		return exitFail
	}
	return dnsError(stderr, err)
}

func dnsCheck(stdout io.Writer, client *dns.Client, provider string) exitCode {
	var output strings.Builder
	allOK := true
	for _, zone := range client.Zones {
		result, err := client.Check(context.Background(), zone)
		if err != nil {
			_, _ = fmt.Fprintf(&output, "%s: failed: %s\n", diagnosticArg(zone.Name), diagnosticArg(err.Error()))
			allOK = false
			continue
		}
		switch {
		case result.ZoneName != zone.Name:
			_, _ = fmt.Fprintf(&output, "%s: failed: provider zone name is %s\n",
				diagnosticArg(zone.Name), diagnosticArg(result.ZoneName))
			allOK = false
		case !result.Delegated:
			_, _ = fmt.Fprintf(&output, "%s: failed: nameservers not delegated\n", diagnosticArg(zone.Name))
			allOK = false
		default:
			_, _ = fmt.Fprintf(&output, "%s: ok (%s %s, %d nameservers delegated)\n",
				diagnosticArg(zone.Name), diagnosticArg(provider), diagnosticArg(zone.ID), len(result.Nameservers))
		}
	}
	if code := writeOut(stdout, output.String()); code != exitOK {
		return code
	}
	if allOK {
		return exitOK
	}
	return exitFail
}

type dnsACMERequest struct {
	name       string
	validation string
	timeout    dnsTimeout
}

func parseDNSACME(args []string, stderr io.Writer, deps Deps, auth bool) (dnsACMERequest, exitCode) {
	subcommand := "acme-cleanup"
	hook := "--manual-cleanup-hook"
	if auth {
		subcommand = "acme-auth"
		hook = "--manual-auth-hook"
	}
	fs := flag.NewFlagSet("opsctl dns "+subcommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	timeout := dnsTimeout{duration: 2 * time.Minute, label: "2m"}
	fs.Var(&timeout, "timeout", "")
	var ttl int
	fs.IntVar(&ttl, "ttl", 0, "")
	if err := fs.Parse(args); err != nil {
		return dnsACMERequest{}, writeDNSUsageError(stderr, "invalid dns "+subcommand+" options")
	}
	if dnsFlagGiven(fs, "ttl") && ttl <= 0 {
		return dnsACMERequest{}, writeDNSUsageError(stderr, "--ttl must be a positive integer")
	}
	if len(fs.Args()) != 0 {
		return dnsACMERequest{}, writeDNSUsageError(stderr, "dns "+subcommand+" takes no arguments")
	}
	domain := deps.getenv("CERTBOT_DOMAIN")
	validation := deps.getenv("CERTBOT_VALIDATION")
	if domain == "" || validation == "" {
		_, _ = fmt.Fprintf(stderr, "opsctl: %s must be run by certbot as %s\n", subcommand, hook)
		return dnsACMERequest{}, exitUsage
	}
	return dnsACMERequest{
		name: "_acme-challenge." + domain, validation: validation, timeout: timeout,
	}, exitOK
}

func applyDNSACME(stderr io.Writer, client *dns.Client, request dnsACMERequest, auth bool) exitCode {
	ctx, cancel := context.WithTimeout(context.Background(), request.timeout.duration)
	defer cancel()
	var err error
	if auth {
		// A challenge name is always below its zone's name, even one proving the apex.
		err = client.Add(ctx, request.name, "TXT", dnsBelowTTL, request.validation)
	} else {
		err = client.Remove(ctx, request.name, "TXT", request.validation)
	}
	return dnsChangeResult(stderr, err, request.name, request.timeout.label)
}

func executeDNSACME(stderr io.Writer, client *dns.Client, request dnsACMERequest, auth bool) exitCode {
	if _, code := selectDNSZone(stderr, client, request.name); code != exitOK {
		return code
	}
	return applyDNSACME(stderr, client, request, auth)
}
