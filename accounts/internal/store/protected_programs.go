package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// Program records the last request and host result for an account's program.
type Program struct {
	Name, Account, Group, Data, State string
	Generation                        int64
	SHA256, InstalledBy               string
	Installed                         time.Time
	Reason                            string
}

type programRecord struct {
	Program
	sourceUID  int64
	sourcePath string
	discard    bool
}

const programSelect = "SELECT name, account, data, state, generation, sha256, installed_by, installed, reason, source_uid, source_path, discard FROM protected_programs"

func scanProgram(r scanner) (p programRecord, err error) {
	// Box calls carry telemetry timestamps with microsecond precision.
	var installed int64
	err = r.Scan(&p.Name, &p.Account, &p.Data, &p.State, &p.Generation, &p.SHA256, &p.InstalledBy,
		&installed, &p.Reason, &p.sourceUID, &p.sourcePath, &p.discard)
	p.Installed = time.UnixMicro(installed).UTC()
	p.Group = p.Account + "_" + p.Name
	return p, err
}

func listPrograms(q query, account string) ([]Program, error) {
	return collect(q, func(r scanner) (Program, error) {
		p, err := scanProgram(r)
		return p.Program, err
	}, programSelect+" WHERE account = ? ORDER BY name", account)
}

// Programs lists the programs of an account in name order.
func (s *recordReader) Programs(ctx context.Context, account string) ([]Program, error) {
	return read(ctx, s, account != "", func(q query) ([]Program, error) {
		if _, err := getAccount(q, account); err != nil {
			return nil, err
		}
		return listPrograms(q, account)
	})
}

// ProgramsAs lists the programs of an active user's own account.
func (s *Store) ProgramsAs(ctx context.Context, actor string) ([]Program, error) {
	return read(ctx, &s.recordReader, actor != "", func(q query) ([]Program, error) {
		u, err := readActor(q, actor, false)
		if err != nil {
			return nil, err
		}
		return listPrograms(q, u.Account)
	})
}

func prepareInstall(q query, account, name, data string) (programRecord, error) {
	group, err := valid.GroupName(account, name)
	if err != nil {
		return programRecord{}, ErrUnreachable
	}
	p, err := scanProgram(q.row(programSelect+" WHERE account = ? AND name = ?", account, name))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := claimName(q, group); err != nil {
			return programRecord{}, err
		}
		var count int
		if err := q.row("SELECT count(*) FROM protected_programs WHERE account = ?", account).Scan(&count); err != nil {
			return programRecord{}, err
		}
		if count >= protocol.MaxPrograms {
			return programRecord{}, ErrTooManyPrograms
		}
		if _, err := insertGroup(q, group, account, true); err != nil {
			return programRecord{}, err
		}
		if data == "" {
			data = name
		}
		return programRecord{Program: Program{Name: name, Account: account, Group: group, Data: data}}, nil
	case err != nil:
		return programRecord{}, err
	case p.State == protocol.ProgramRemoving:
		return programRecord{}, ErrProgramRemoving
	case data != "" && data != p.Data:
		return programRecord{}, ErrDataChange
	default:
		return p, nil
	}
}

func writeProgram(q query, p programRecord) error {
	return q.exec(`INSERT INTO protected_programs
		(account, name, data, state, sha256, installed_by, installed, generation, source_uid, source_path, discard, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (account, name) DO UPDATE SET state = excluded.state, sha256 = excluded.sha256,
		installed_by = excluded.installed_by, installed = excluded.installed, generation = excluded.generation,
		source_uid = excluded.source_uid, source_path = excluded.source_path, discard = excluded.discard, reason = excluded.reason`,
		p.Account, p.Name, p.Data, p.State, p.SHA256, p.InstalledBy, p.Installed.UnixMicro(),
		p.Generation, p.sourceUID, p.sourcePath, p.discard, p.Reason)
}

// InstallProgramAs requests installation from an active admin's source path.
func (s *Store) InstallProgramAs(ctx context.Context, actor, name, data, source string) (Program, error) {
	return s.installProgramAs(ctx, actor, name, data, source, s.stamp)
}

// InstallProgramAtAs uses the time sampled by the box call.
func (s *Store) InstallProgramAtAs(ctx context.Context, actor, name, data, source string, at time.Time) (Program, error) {
	return s.installProgramAs(ctx, actor, name, data, source, at.UTC)
}

func (s *Store) installProgramAs(ctx context.Context, actor, name, data, source string, stamp func() time.Time) (Program, error) {
	shape := actor != "" && valid.ProgramName(name) == nil && (data == "" || valid.ProgramName(data) == nil) &&
		valid.SourcePath(actor, source) == nil
	return write(ctx, s, shape, func(w *writing) (Program, error) {
		u, err := readActor(w.query, actor, true)
		if err != nil {
			return Program{}, err
		}
		p, err := prepareInstall(w.query, u.Account, name, data)
		if err != nil {
			return Program{}, err
		}
		p.Generation, err = allocate(w.query, "program_generation", 1)
		if err != nil {
			return Program{}, err
		}
		p.State, p.InstalledBy, p.Installed, p.Reason = protocol.ProgramInstalling, actor, stamp(), ""
		p.sourceUID, p.sourcePath, p.discard = u.UID, source, false
		if err := writeProgram(w.query, p); err != nil {
			return Program{}, err
		}
		return p.Program, bumpAccount(w, p.Account)
	})
}

func checkProgramBackup(q query, p Program, stamp time.Time) error {
	var shared bool
	if err := q.row(`SELECT EXISTS (SELECT 1 FROM protected_programs
		WHERE account = ? AND name <> ? AND data = ? AND state <> ?)`,
		p.Account, p.Name, p.Data, protocol.ProgramRemoving).Scan(&shared); err != nil {
		return err
	}
	if shared {
		return nil
	}
	a, err := getAccount(q, p.Account)
	if err != nil {
		return err
	}
	h, err := getHost(q, a.Host)
	if err != nil {
		return err
	}
	backup, err := accountBackup(q, a, h)
	if err != nil {
		return err
	}
	settings, err := readBackupSettings(q)
	if err != nil {
		return err
	}
	if BackupHealth(backup, settings, stamp) != BackupHealthy {
		return ErrBackupUnhealthy
	}
	return nil
}

// RemoveProgramAs requests removal of a program in an active admin's account.
func (s *Store) RemoveProgramAs(ctx context.Context, actor, name string, discard bool) (Program, error) {
	p, _, err := s.RemoveProgramChangeAs(ctx, actor, name, discard)
	return p, err
}

type programChange struct {
	program Program
	changed bool
}

// RemoveProgramChangeAs also reports whether the transaction recorded a request.
func (s *Store) RemoveProgramChangeAs(ctx context.Context, actor, name string, discard bool) (Program, bool, error) {
	out, err := write(ctx, s, actor != "", func(w *writing) (programChange, error) {
		u, err := readActor(w.query, actor, true)
		if err != nil {
			return programChange{}, err
		}
		p, err := scanProgram(w.row(programSelect+" WHERE account = ? AND name = ?", u.Account, name))
		if err != nil {
			return programChange{}, err
		}
		if p.State == protocol.ProgramRemoving {
			return programChange{program: p.Program}, nil
		}
		if !discard {
			if err := checkProgramBackup(w.query, p.Program, s.stamp()); err != nil {
				return programChange{}, err
			}
		}
		p.Generation, err = allocate(w.query, "program_generation", 1)
		if err != nil {
			return programChange{}, err
		}
		p.State, p.Reason = protocol.ProgramRemoving, ""
		p.sourceUID, p.sourcePath, p.discard = 0, "", discard
		if err := writeProgram(w.query, p); err != nil {
			return programChange{}, err
		}
		return programChange{program: p.Program, changed: true}, bumpAccount(w, p.Account)
	})
	return out.program, out.changed, err
}

func foldProtectedReport(q query, host string, report []protocol.Protected) ([]protocol.Protected, bool, error) {
	var kept []protocol.Protected
	if report != nil {
		kept = make([]protocol.Protected, 0, len(report))
	}
	var settled bool
	for _, entry := range report {
		var account, state string
		err := q.row("SELECT slug, state FROM accounts WHERE host = ? AND gid = ?", host, entry.GID).Scan(&account, &state)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		kept = append(kept, entry)
		if state == AccountRemoving {
			continue
		}
		for _, p := range entry.Programs {
			changed, err := foldProgramReport(q, account, p)
			if err != nil {
				return nil, false, err
			}
			settled = settled || changed
		}
	}
	return kept, settled, nil
}

func foldProgramReport(q query, account string, reported protocol.ProgramReport) (bool, error) {
	p, err := scanProgram(q.row(programSelect+" WHERE account = ? AND name = ?", account, reported.Name))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	case reported.Generation < p.Generation:
		return false, nil
	case p.State == protocol.ProgramRemoving && reported.Reason == "":
		if err := q.exec("DELETE FROM protected_programs WHERE account = ? AND name = ?", account, p.Name); err != nil {
			return false, err
		}
		return true, deleteProtectedGroup(q, p.Group)
	}
	p.SHA256 = reported.SHA256
	settled := p.State != protocol.ProgramInstalled
	if settled {
		p.State, p.Reason = protocol.ProgramInstalled, reported.Reason
		p.sourceUID, p.sourcePath, p.discard = 0, "", false
	}
	return settled, writeProgram(q, p)
}
