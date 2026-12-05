package pages

import (
	"context"

	"github.com/ikigenba/ikigenba/accounts/internal/store"
)

func protectedRows(ctx context.Context, snapshot *store.Snapshot, accounts []store.Account, report *store.Report) ([]ProtectedRow, error) {
	reasons := make(map[int64]string)
	if report != nil {
		for _, entry := range report.Body.Protected {
			if _, ok := reasons[entry.GID]; !ok {
				reasons[entry.GID] = entry.Reason
			}
		}
	}
	rows := make([]ProtectedRow, 0, len(accounts))
	for _, account := range accounts {
		groups, err := snapshot.Groups(ctx, account.Slug)
		if err != nil {
			return nil, err
		}
		programs, err := snapshot.Programs(ctx, account.Slug)
		if err != nil {
			return nil, err
		}
		row := ProtectedRow{
			Account: account.Slug, Reason: reasons[account.GID],
			Groups: make([]GroupRow, 0, len(groups)), Programs: make([]ProgramRow, 0, len(programs)),
		}
		for _, group := range groups {
			row.Groups = append(row.Groups, GroupRow{
				Name: group.Name, Program: group.Program, Members: append([]string{}, group.Members...),
			})
		}
		for _, program := range programs {
			installed, installedText := stamps(program.Installed, SecondLayout)
			row.Programs = append(row.Programs, ProgramRow{
				Name: program.Name, Group: program.Group, Data: program.Data, SHA256: program.SHA256,
				InstalledBy: program.InstalledBy, Installed: installed, InstalledText: installedText,
				State: program.State, Reason: program.Reason,
			})
		}
		rows = append(rows, row)
	}
	return rows, nil
}
