package tools

import "github.com/ikigenba/ikigenba/accounts/internal/store"

// Group describes an account group and its members.
type Group struct {
	Name    string   `json:"name" mcp:"required"`
	Program bool     `json:"program" mcp:"required"`
	Members []string `json:"members" mcp:"required"`
}

// Program summarizes a protected program and its latest install.
type Program struct {
	Name        string `json:"name" mcp:"required"`
	Group       string `json:"group" mcp:"required"`
	Data        string `json:"data" mcp:"required"`
	SHA256      string `json:"sha256" mcp:"required"`
	InstalledBy string `json:"installed_by" mcp:"required"`
	Installed   string `json:"installed" mcp:"required"`
	State       string `json:"state" mcp:"required"`
	Reason      string `json:"reason" mcp:"required"`
}

// GroupAnswer maps a store group to the MCP answer.
func GroupAnswer(group store.Group) Group {
	return Group{Name: group.Name, Program: group.Program, Members: append([]string{}, group.Members...)}
}

// ProgramAnswer maps a store program to the MCP answer.
func ProgramAnswer(program store.Program) Program {
	return Program{
		Name: program.Name, Group: program.Group, Data: program.Data, SHA256: program.SHA256,
		InstalledBy: program.InstalledBy, Installed: stamp(program.Installed), State: program.State, Reason: program.Reason,
	}
}

// GroupList maps the store's ordered groups to a non-nil slice of answers.
func GroupList(groups []store.Group) []Group {
	list := make([]Group, 0, len(groups))
	for _, group := range groups {
		list = append(list, GroupAnswer(group))
	}
	return list
}

// ProgramList maps the store's ordered programs to a non-nil slice of answers.
func ProgramList(programs []store.Program) []Program {
	list := make([]Program, 0, len(programs))
	for _, program := range programs {
		list = append(list, ProgramAnswer(program))
	}
	return list
}
