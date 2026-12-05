package machine

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// Group is a simulated protected group and its members.
type Group struct {
	Account, Name string
	GID           int64
	Members       []string
}

// Program is a protected executable held by a simulated host.
type Program struct {
	Account, Name, Group, Data, SHA256 string
	Generation                         int64
}

type memoryProtected struct {
	groups    []Group
	installed map[string]Program
	// Keep acknowledgements for desired and installed programs.
	acted map[string]programAction
}

type programAction struct {
	generation int64
	reason     string
}

// ReleasesProtectedData reports whether removing p releases its account's data.
func ReleasesProtectedData(account protocol.Account, p protocol.Program) bool {
	return account.State == protocol.AccountActive && account.ProtectedUID != 0 &&
		p.State == protocol.ProgramRemoving && !p.Discard &&
		!slices.ContainsFunc(account.Programs, func(other protocol.Program) bool {
			return other.State != protocol.ProgramRemoving && other.Data == p.Data
		})
}

// ReleasingProtectedData reports whether an account is awaiting a data final.
func ReleasingProtectedData(account protocol.Account) bool {
	return slices.ContainsFunc(account.Programs, func(p protocol.Program) bool {
		return ReleasesProtectedData(account, p)
	})
}

func (m *Memory) applyProtected(account protocol.Account, backup *protocol.Backup) {
	state := m.protected[account.Slug]
	if state == nil {
		state = &memoryProtected{installed: make(map[string]Program), acted: make(map[string]programAction)}
		m.protected[account.Slug] = state
	}
	state.groups = make([]Group, 0, len(account.Groups))
	for _, group := range account.Groups {
		members := slices.Clone(group.Members)
		slices.Sort(members)
		state.groups = append(state.groups, Group{
			Account: account.Slug, Name: group.Name, GID: group.GID, Members: members,
		})
	}
	canSave := backup != nil && backup.Bucket != "" && backup.Settings.EveryMinutes > 0 &&
		credentialsFor(backup, account.Slug).AccessKeyID != "" && !m.failing[account.Slug]
	for _, p := range account.Programs {
		if p.Generation <= state.acted[p.Name].generation {
			continue
		}
		var reason string
		switch p.State {
		case protocol.ProgramInstalling:
			reason = state.install(account, p)
		case protocol.ProgramRemoving:
			reason = state.remove(account.Programs, p, canSave)
		default:
			continue
		}
		state.acted[p.Name] = programAction{generation: p.Generation, reason: reason}
	}
}

func (m *Memory) pruneProgramActions(accounts []protocol.Account) {
	if len(m.protected) == 0 {
		return
	}
	programs := make(map[string][]protocol.Program, len(accounts))
	for _, account := range accounts {
		programs[account.Slug] = account.Programs
	}
	for slug, state := range m.protected {
		if len(state.acted) != 0 {
			desired := programs[slug]
			retained := make(map[string]programAction, len(desired)+len(state.installed))
			for _, program := range desired {
				if action, ok := state.acted[program.Name]; ok {
					retained[program.Name] = action
				}
			}
			for name := range state.installed {
				retained[name] = state.acted[name]
			}
			state.acted = retained
		}
		if len(state.groups) == 0 && len(state.acted) == 0 && len(state.installed) == 0 {
			delete(m.protected, slug)
		}
	}
}

func (s *memoryProtected) install(account protocol.Account, p protocol.Program) string {
	if p.Group != account.Slug+"_"+p.Name || !slices.ContainsFunc(account.Groups, func(g protocol.Group) bool {
		return g.Name == p.Group
	}) {
		return protocol.ReasonNoGroup
	}
	digest := sha256.Sum256([]byte(p.SourcePath))
	s.installed[p.Name] = Program{
		Account: account.Slug, Name: p.Name, Group: p.Group, Data: p.Data,
		SHA256: hex.EncodeToString(digest[:]), Generation: p.Generation,
	}
	return ""
}

func (s *memoryProtected) remove(programs []protocol.Program, p protocol.Program, canSave bool) string {
	shared := slices.ContainsFunc(programs, func(other protocol.Program) bool {
		return other.Name != p.Name && other.State != protocol.ProgramRemoving && other.Data == p.Data
	})
	if !p.Discard && !canSave && !shared {
		return protocol.ReasonNotBackedUp
	}
	delete(s.installed, p.Name)
	return ""
}

func (m *Memory) snapshotProtected(out *Snapshot) {
	for _, state := range m.protected {
		for _, group := range state.groups {
			group.Members = slices.Clone(group.Members)
			out.Groups = append(out.Groups, group)
		}
		for _, program := range state.installed {
			out.Programs = append(out.Programs, program)
		}
	}
	slices.SortFunc(out.Groups, func(a, b Group) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Programs, func(a, b Program) int {
		return cmp.Or(cmp.Compare(a.Account, b.Account), cmp.Compare(a.Name, b.Name))
	})
}

func (m *Memory) protectedReport(accounts []protocol.Account) []protocol.Protected {
	var report []protocol.Protected
	for _, account := range accounts {
		if account.State != protocol.AccountActive || account.ProtectedUID == 0 {
			continue
		}
		entry := protocol.Protected{GID: account.GID}
		state := m.protected[account.Slug]
		for _, p := range account.Programs {
			program := protocol.ProgramReport{Name: p.Name}
			if state != nil {
				action := state.acted[p.Name]
				program.SHA256 = state.installed[p.Name].SHA256
				program.Generation, program.Reason = action.generation, action.reason
			}
			entry.Programs = append(entry.Programs, program)
		}
		slices.SortFunc(entry.Programs, func(a, b protocol.ProgramReport) int { return cmp.Compare(a.Name, b.Name) })
		report = append(report, entry)
	}
	slices.SortFunc(report, func(a, b protocol.Protected) int { return cmp.Compare(a.GID, b.GID) })
	return report
}
