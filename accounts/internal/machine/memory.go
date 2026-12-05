package machine

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// Fixed facts reported by a simulated host.
const (
	MemoryOS                = "Simulated Amazon Linux 2023"
	MemoryKernel            = "simulated"
	MemoryUsed        int64 = 512 << 20
	MemoryAvailable   int64 = 3 << 30
	MemoryDiskUsed    int64 = 1 << 30
	MemoryInodesUsed  int64 = 50000
	MemoryInodesTotal int64 = 10000000
	MemoryBanTime           = 10 * time.Minute
)

// MemoryTemplateCommit identifies the simulated template.
const MemoryTemplateCommit = "0123456789abcdef0123456789abcdef01234567"

// MemorySeedFiles returns the paths of the simulated template's seed files.
func MemorySeedFiles() []string {
	return []string{".gitignore", "AGENTS.md", "data/.keep"}
}

// MemoryHomeFiles returns the paths of the simulated template's home files.
func MemoryHomeFiles() []string {
	return []string{"AGENTS.md"}
}

// MemoryConfig controls timing on a simulated host.
type MemoryConfig struct {
	ApplyDelay time.Duration
	Sleep      func(context.Context, time.Duration)
	Now        func() time.Time
	Disks      *Disks
	Put        func(c protocol.Credentials, key string) error
}

// Account is the account identity present on a simulated host.
type Account struct {
	Slug         string
	GID          int64
	ProtectedUID int64
}

// User is a login account on a simulated host.
type User struct {
	Name, Account string
	UID           int64
	Locked        bool
	Keys          []string
}

// Seed records the files and first commit of a simulated account folder.
type Seed struct {
	Account                        string
	Files                          []string
	Commits                        int
	Author, Email, Message, Commit string
}

// Home records the template paths installed for a simulated user.
type Home struct {
	User, Account string
	Files         []string
	Commit        string
}

// Snapshot describes the current contents of a simulated host.
type Snapshot struct {
	Accounts  []Account
	Users     []User
	Folders   []string
	Daemon    string
	Applies   int
	Allowlist []string
	Bans      []protocol.Ban
	Hostname  string
	Seeds     []Seed
	Backups   []protocol.AccountBackup
	Restored  []string
	Restores  []protocol.RestoreResult
	Homes     []Home
	Groups    []Group
	Programs  []Program
}

// Memory is an in-memory machine for tests and sandbox hosts.
type Memory struct {
	mu               sync.Mutex
	cfg              MemoryConfig
	booted           time.Time
	accounts         map[string]Account
	protected        map[string]*memoryProtected
	users            map[string]User
	disk             *memoryDisk
	identity         *byte
	daemon           string
	applies          int
	failure          error
	allowlist        []string
	bans             map[string]protocol.Ban
	hostname         string
	backupMu         sync.Mutex
	streamMu         sync.Mutex
	backups          map[string]*memoryBackup
	failing          map[string]bool
	lastPass         backupSelection
	hostBackup       protocol.HostBackup
	hostFinalVersion int64
	lockedClose      string
	lockedVersion    int64
	close            passDelay
	restore          passDelay
	requests         map[string]memoryRequest
}

// NewMemory makes an empty simulated host.
func NewMemory(cfg MemoryConfig) *Memory {
	if cfg.Sleep == nil {
		cfg.Sleep = func(ctx context.Context, duration time.Duration) {
			timer := time.NewTimer(duration)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
			}
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Disks == nil {
		cfg.Disks = NewDisks()
	}
	if cfg.Put == nil {
		cfg.Put = func(protocol.Credentials, string) error { return nil }
	}
	return &Memory{
		cfg: cfg, booted: cfg.Now().UTC().Truncate(time.Second),
		accounts: make(map[string]Account), users: make(map[string]User),
		protected: make(map[string]*memoryProtected),
		identity:  new(byte), bans: make(map[string]protocol.Ban),
		failing: make(map[string]bool), requests: make(map[string]memoryRequest),
	}
}

// State returns independent copies of the simulated host's records.
func (m *Memory) State() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Snapshot{
		Daemon: m.daemon, Applies: m.applies, Allowlist: slices.Clone(m.allowlist), Bans: m.activeBans(),
		Hostname: m.hostname,
	}
	for _, account := range m.accounts {
		out.Accounts = append(out.Accounts, account)
	}
	for _, user := range m.users {
		user.Keys = slices.Clone(user.Keys)
		out.Users = append(out.Users, user)
	}
	sort.Slice(out.Accounts, func(i, j int) bool { return out.Accounts[i].Slug < out.Accounts[j].Slug })
	sort.Slice(out.Users, func(i, j int) bool { return out.Users[i].Name < out.Users[j].Name })
	if m.disk != nil {
		m.disk.snapshot(&out)
	}
	out.Backups, out.Restores = m.backupReport(m.lastPass)
	m.snapshotProtected(&out)
	return out
}

// RangeUnlockedUsers visits the name and uid of each unlocked applied user.
// The callback runs under the machine's lock and must not call this machine.
func (m *Memory) RangeUnlockedUsers(visit func(name string, uid int64)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, user := range m.users {
		if !user.Locked {
			visit(user.Name, user.UID)
		}
	}
}

// Ban records a simulated jail ban when the address is eligible.
func (m *Memory) Ban(address string) {
	if canonical, err := valid.Address(address); err != nil || canonical != address {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.allowed(address) {
		return
	}
	now := m.cfg.Now()
	m.expireBans(now)
	if _, exists := m.bans[address]; !exists && len(m.bans) >= protocol.MaxBans {
		return
	}
	start := now.UTC().Truncate(time.Second)
	m.bans[address] = protocol.Ban{Address: address, Banned: start, Expires: start.Add(MemoryBanTime)}
}

func (m *Memory) allowed(address string) bool {
	for _, entry := range m.allowlist {
		if valid.Covers(entry, address) {
			return true
		}
	}
	return false
}

func (m *Memory) expireBans(now time.Time) {
	for address, ban := range m.bans {
		if !ban.Expires.After(now) {
			delete(m.bans, address)
		}
	}
}

func (m *Memory) activeBans() []protocol.Ban {
	m.expireBans(m.cfg.Now())
	var bans []protocol.Ban
	for _, ban := range m.bans {
		bans = append(bans, ban)
	}
	sort.Slice(bans, func(i, j int) bool {
		if bans[i].Banned.Equal(bans[j].Banned) {
			return bans[i].Address < bans[j].Address
		}
		return bans[i].Banned.After(bans[j].Banned)
	})
	return bans
}

// SetFailure sets the error returned by later Apply calls.
func (m *Memory) SetFailure(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failure = err
}

// Apply makes the simulated host match the requested state.
func (m *Memory) Apply(ctx context.Context, s protocol.DesiredState) error {
	m.cfg.Sleep(ctx, m.cfg.ApplyDelay)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.failure != nil {
		return m.failure
	}
	if s.DataVolume == "" && (len(s.Accounts) != 0 || len(s.Users) != 0) {
		return ErrNoDataVolume
	}
	for _, account := range s.Accounts {
		if valid.Slug(account.Slug) != nil {
			return ErrInvalidState
		}
	}
	host := s.Host
	if s.Domain != "" {
		host += "." + s.Domain
	}
	var restoreID string
	if s.Backup != nil && s.Backup.Restore != nil {
		restoreID = s.Backup.Restore.ID
	}
	disk := m.cfg.Disks.lockDisk(s.DataVolume, m.identity, restoreID)
	if disk != nil {
		defer disk.mu.Unlock()
		for _, account := range s.Accounts {
			if gid, exists := disk.folders[account.Slug]; exists && account.State == protocol.AccountActive && gid != account.GID {
				return fmt.Errorf("%s (gid %d): %w", account.Slug, gid, ErrFolderTaken)
			}
		}
	}
	if s.Backup != nil && s.Backup.Close != "" {
		m.lockedClose, m.lockedVersion = s.Backup.Close, s.Version
	}
	m.disk = disk
	for _, account := range s.Accounts {
		switch account.State {
		case protocol.AccountActive:
			m.accounts[account.Slug] = Account{Slug: account.Slug, GID: account.GID, ProtectedUID: account.ProtectedUID}
			if account.ProtectedUID != 0 {
				m.applyProtected(account, s.Backup)
			}
			if _, exists := disk.folders[account.Slug]; !exists {
				disk.folders[account.Slug] = account.GID
				disk.seeds[account.Slug] = Seed{
					Account: account.Slug, Files: MemorySeedFiles(), Commits: 1,
					Author: account.Slug, Email: account.Slug + "@" + host, Message: SeedMessage,
					Commit: MemoryTemplateCommit,
				}
			}
		case protocol.AccountRemoved:
			delete(m.accounts, account.Slug)
			delete(m.protected, account.Slug)
			if gid, exists := disk.folders[account.Slug]; exists && gid == account.GID {
				delete(disk.folders, account.Slug)
				delete(disk.seeds, account.Slug)
			}
		}
	}
	m.pruneProgramActions(s.Accounts)
	named := make(map[string]struct{}, len(s.Users))
	for _, user := range s.Users {
		named[user.Name] = struct{}{}
		_, held := m.users[user.Name]
		switch user.State {
		case protocol.UserActive, protocol.UserLocked:
			if _, exists := m.disk.homes[user.Name]; !held && !exists {
				m.disk.homes[user.Name] = Home{
					User: user.Name, Account: user.Account, Files: MemoryHomeFiles(), Commit: MemoryTemplateCommit,
				}
			}
			m.users[user.Name] = User{Name: user.Name, Account: user.Account, UID: user.UID, Locked: user.State == protocol.UserLocked, Keys: slices.Clone(user.Keys)}
		case protocol.UserDeleted:
			if held {
				delete(m.disk.homes, user.Name)
			}
			delete(m.users, user.Name)
		}
	}
	for name, user := range m.users {
		if _, ok := named[name]; !ok {
			user.Locked = true
			m.users[name] = user
		}
	}
	m.allowlist = slices.Clone(s.Allowlist)
	slices.Sort(m.allowlist)
	for _, address := range s.Unban {
		delete(m.bans, address)
	}
	for address := range m.bans {
		if m.allowed(address) {
			delete(m.bans, address)
		}
	}
	if s.Domain != "" {
		m.hostname = host
	}
	m.applies++
	return nil
}

// Inspect reports simulated usage, accounts and template commits.
func (m *Memory) Inspect(_ context.Context, s protocol.DesiredState) (protocol.Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	disk := func(gb int) protocol.Disk {
		return protocol.Disk{UsedBytes: MemoryDiskUsed, SizeBytes: int64(gb) << 30, InodesUsed: MemoryInodesUsed, InodesTotal: MemoryInodesTotal}
	}
	report := protocol.Report{
		OS: MemoryOS, Kernel: MemoryKernel, Booted: m.booted,
		MemoryUsed: MemoryUsed, MemoryAvailable: MemoryAvailable, Root: disk(s.RootGB),
		Allowlist: slices.Clone(m.allowlist), Bans: m.activeBans(),
		Hostname: m.hostname,
	}
	report.BanTotal = len(report.Bans)
	if s.DataVolume != "" {
		report.Data = disk(s.DataGB)
	}
	if m.disk != nil {
		report.Seeds, report.Homes = m.disk.templateReport(s)
	}
	users := make(map[string][]protocol.SliceUser, len(m.accounts))
	for _, user := range m.users {
		users[user.Account] = append(users[user.Account], protocol.SliceUser{Name: user.Name})
	}
	for slug := range m.accounts {
		members := users[slug]
		slices.SortFunc(members, func(a, b protocol.SliceUser) int { return cmp.Compare(a.Name, b.Name) })
		report.Slices = append(report.Slices, protocol.Slice{Account: slug, Users: members})
	}
	slices.SortFunc(report.Slices, func(a, b protocol.Slice) int { return cmp.Compare(a.Account, b.Account) })
	selection := selectBackups(s)
	report.Backups, report.Restores = m.backupReport(selection)
	report.Protected = m.protectedReport(s.Accounts)
	report.HostBackup = m.hostBackup
	if selection.close == "" || report.HostBackup.Final.ID != selection.close {
		report.HostBackup.Final = protocol.Step{}
	}
	return report, nil
}

// Relieve leaves the simulated machine as it is.
func (m *Memory) Relieve(ctx context.Context, _ protocol.DesiredState) error {
	return ctx.Err()
}

// InstallDaemon verifies the body and records its digest on success.
func (m *Memory) InstallDaemon(ctx context.Context, body io.Reader, digest string) error {
	if err := VerifyDaemon(ctx, nil, body, digest); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.daemon = digest
	return nil
}
