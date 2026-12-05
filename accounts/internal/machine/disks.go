package machine

import (
	"cmp"
	"slices"
	"sync"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// Disks holds the volumes shared by a sandbox's simulated machines.
type Disks struct {
	mu      sync.Mutex
	volumes map[string]*memoryDisk
}

// NewDisks makes an empty set of simulated volumes.
func NewDisks() *Disks {
	return &Disks{volumes: make(map[string]*memoryDisk)}
}

type memoryDisk struct {
	mu        sync.Mutex
	owner     *byte
	restoreID string
	folders   map[string]int64
	seeds     map[string]Seed
	homes     map[string]Home
	databases map[string]map[string]*memoryDatabase
	replicas  map[string]*memoryReplicas
	restored  map[string]struct{}
	copies    map[copyScope]*memoryCopies
}

type memoryDatabase struct {
	wal bool
}

type memoryReplicas struct {
	gid       int64
	databases map[string]*memoryReplica
}

type memoryReplica struct {
	started bool
	facts   protocol.Database
}

type copyScope struct {
	account   string
	user      string
	protected bool
}

type memoryCopies struct {
	paths           map[string]struct{}
	fileDirectories map[string]struct{}
}

// lockDisk returns the requested disk with its lock held, or nil for no volume.
func (d *Disks) lockDisk(volume string, owner *byte, restoreID string) *memoryDisk {
	if volume == "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	disk := d.volumes[volume]
	if disk == nil {
		disk = &memoryDisk{
			owner: owner, restoreID: restoreID, folders: make(map[string]int64), seeds: make(map[string]Seed),
			homes:     make(map[string]Home),
			databases: make(map[string]map[string]*memoryDatabase), restored: make(map[string]struct{}),
			replicas: make(map[string]*memoryReplicas),
			copies:   make(map[copyScope]*memoryCopies),
		}
		d.volumes[volume] = disk
	}
	disk.mu.Lock()
	return disk
}

func (d *memoryDisk) snapshot(out *Snapshot) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for slug := range d.folders {
		out.Folders = append(out.Folders, slug)
	}
	for _, seed := range d.seeds {
		seed.Files = slices.Clone(seed.Files)
		out.Seeds = append(out.Seeds, seed)
	}
	for slug := range d.restored {
		out.Restored = append(out.Restored, slug)
	}
	for _, home := range d.homes {
		home.Files = slices.Clone(home.Files)
		out.Homes = append(out.Homes, home)
	}
	slices.Sort(out.Folders)
	slices.SortFunc(out.Seeds, func(a, b Seed) int { return cmp.Compare(a.Account, b.Account) })
	slices.Sort(out.Restored)
	slices.SortFunc(out.Homes, func(a, b Home) int { return cmp.Compare(a.User, b.User) })
}

func (d *memoryDisk) templateReport(s protocol.DesiredState) ([]protocol.Seed, []protocol.Home) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var seeds []protocol.Seed
	var homes []protocol.Home
	for _, account := range s.Accounts {
		if seed, exists := d.seeds[account.Slug]; exists && account.State == protocol.AccountActive {
			seeds = append(seeds, protocol.Seed{GID: account.GID, Commit: seed.Commit})
		}
	}
	for _, user := range s.Users {
		if home, exists := d.homes[user.Name]; exists && (user.State == protocol.UserActive || user.State == protocol.UserLocked) {
			homes = append(homes, protocol.Home{UID: user.UID, Commit: home.Commit})
		}
	}
	slices.SortFunc(seeds, func(a, b protocol.Seed) int { return cmp.Compare(a.GID, b.GID) })
	slices.SortFunc(homes, func(a, b protocol.Home) int { return cmp.Compare(a.UID, b.UID) })
	return seeds, homes
}

func (d *memoryDisk) addDatabase(account, path string, wal bool) {
	if d.databases[account] == nil {
		d.databases[account] = make(map[string]*memoryDatabase)
	}
	d.databases[account][path] = &memoryDatabase{wal: wal}
	if replicas := d.replicas[account]; replicas != nil {
		delete(replicas.databases, path)
	}
}

func (d *memoryDisk) pruneReplicas(accounts map[string]int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for slug, replicas := range d.replicas {
		if gid, keep := accounts[slug]; !keep || gid != replicas.gid {
			delete(d.replicas, slug)
		}
	}
}

// AddDatabase replaces the database at path on the current volume.
func (m *Memory) AddDatabase(account, path string, wal bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.disk == nil {
		return
	}
	m.disk.mu.Lock()
	defer m.disk.mu.Unlock()
	m.disk.addDatabase(account, path, wal)
}

// FailBackups controls failures on subsequent passes.
func (m *Memory) FailBackups(account string, fail bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fail {
		m.failing[account] = true
	} else {
		delete(m.failing, account)
	}
}
