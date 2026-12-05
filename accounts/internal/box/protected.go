package box

import (
	"context"
	"errors"
	"strings"

	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
	"github.com/ikigenba/ikigenba/accounts/internal/trail"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

func (cfg Config) groups(ctx context.Context, c identity.Caller, _ NoArgs) (GroupList, error) {
	name := actor(c)
	if name == "" {
		return GroupList{}, errors.New(tools.NoUser)
	}
	groups, err := cfg.Store.GroupsAs(ctx, name)
	if err != nil {
		return GroupList{}, storeError(err, tools.NoUser)
	}
	return GroupList{Groups: tools.GroupList(groups)}, nil
}

func (cfg Config) programs(ctx context.Context, c identity.Caller, _ NoArgs) (ProgramList, error) {
	name := actor(c)
	if name == "" {
		return ProgramList{}, errors.New(tools.NoUser)
	}
	programs, err := cfg.Store.ProgramsAs(ctx, name)
	if err != nil {
		return ProgramList{}, storeError(err, tools.NoUser)
	}
	return ProgramList{Programs: tools.ProgramList(programs)}, nil
}

func (cfg Config) createGroup(ctx context.Context, _ identity.Caller, a GroupArgs, r changeRecord) (tools.Group, error) {
	// Check the guard before inspecting the full name. The write checks it again
	// in its own transaction before creating the group.
	if err := cfg.Store.AdminCheck(ctx, r.actor); err != nil {
		return tools.Group{}, storeError(err, NoGroup)
	}
	account, short, _ := strings.Cut(a.Name, "_")
	if _, err := valid.GroupName(account, short); err != nil {
		return tools.Group{}, errors.New(tools.InvalidName)
	}
	g, err := cfg.Store.CreateGroupInAs(ctx, r.actor, account, short)
	if err != nil {
		return tools.Group{}, storeError(err, NoGroup)
	}
	trail.GroupCreated(ctx, cfg.Telemetry, g.Account, r.host, g.Name)
	return tools.GroupAnswer(g), nil
}

func (cfg Config) deleteGroup(ctx context.Context, _ identity.Caller, a GroupArgs, r changeRecord) (tools.Group, error) {
	g, err := cfg.Store.DeleteGroupAs(ctx, r.actor, a.Name)
	if err != nil {
		return tools.Group{}, storeError(err, NoGroup)
	}
	trail.GroupDeleted(ctx, cfg.Telemetry, g.Account, r.host, g.Name)
	return tools.GroupAnswer(g), nil
}

func (cfg Config) groupMemberChange(
	update func(context.Context, string, string, string) (store.Group, bool, error),
	report func(context.Context, *telemetry.Writer, string, string, string, string),
) func(context.Context, identity.Caller, MemberArgs, changeRecord) (tools.Group, error) {
	return func(ctx context.Context, _ identity.Caller, a MemberArgs, r changeRecord) (tools.Group, error) {
		g, changed, err := update(ctx, r.actor, a.Group, a.User)
		if err != nil {
			return tools.Group{}, storeError(err, tools.NoUser)
		}
		if changed {
			report(ctx, cfg.Telemetry, g.Account, r.host, g.Name, a.User)
		}
		return tools.GroupAnswer(g), nil
	}
}

func (cfg Config) installProgram(ctx context.Context, _ identity.Caller, a InstallArgs, r changeRecord) (tools.Program, error) {
	if err := cfg.Store.AdminCheck(ctx, r.actor); err != nil {
		return tools.Program{}, storeError(err, NoProgram)
	}
	var data string
	if a.Data != nil {
		data = *a.Data
	}
	if valid.ProgramName(a.Name) != nil || (data != "" && valid.ProgramName(data) != nil) {
		return tools.Program{}, errors.New(tools.InvalidName)
	}
	if _, err := valid.GroupName(r.account, a.Name); err != nil {
		return tools.Program{}, errors.New(tools.InvalidName)
	}
	if valid.SourcePath(r.actor, a.Path) != nil {
		return tools.Program{}, errors.New(tools.InvalidPath)
	}
	p, err := cfg.Store.InstallProgramAtAs(ctx, r.actor, a.Name, data, a.Path, cfg.Telemetry.Now())
	if err != nil {
		return tools.Program{}, storeError(err, NoProgram)
	}
	trail.ProgramInstallAsked(ctx, cfg.Telemetry, p.Account, r.host, p.Name, p.Group, p.Data)
	return tools.ProgramAnswer(p), nil
}

func (cfg Config) removeProgram(ctx context.Context, _ identity.Caller, a RemoveProgramArgs, r changeRecord) (tools.Program, error) {
	discard := a.Discard != nil && *a.Discard
	p, changed, err := cfg.Store.RemoveProgramChangeAs(ctx, r.actor, a.Name, discard)
	if err != nil {
		return tools.Program{}, storeError(err, NoProgram)
	}
	if changed {
		trail.ProgramRemoveAsked(ctx, cfg.Telemetry, p.Account, r.host, p.Name, discard)
	}
	return tools.ProgramAnswer(p), nil
}
