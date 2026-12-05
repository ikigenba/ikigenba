// Package box exposes SSH users' self-service tools.
package box

import (
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

// Actor and tool names.
const (
	ActorPrefix = "ssh:"
	ToolKeys    = "keys"

	ToolGroups            = "groups"
	ToolPrograms          = "programs"
	ToolCreateGroup       = "create_group"
	ToolDeleteGroup       = "delete_group"
	ToolAddGroupMember    = "add_group_member"
	ToolRemoveGroupMember = "remove_group_member"
	ToolInstallProgram    = "install_program"
	ToolRemoveProgram     = "remove_program"
)

// Box tool and argument descriptions.
const (
	DescribeKeys         string = "List your own SSH user's public keys."
	DescribeAddKey       string = "Add a public key to your own SSH user."
	DescribeRemoveKey    string = "Remove a public key from your own SSH user; your last key stays."
	DescribeUsers        string = "List the users of your account."
	DescribeCreateInvite string = "Make an invite link that adds one ordinary user to your account."
	DescribeListInvites  string = "List your account's unused invites."
	DescribeRevokeInvite string = "Revoke an unused invite of your account."
	DescribeLockUser     string = "Lock a user of your account and end their sessions."
	DescribeUnlockUser   string = "Restore access to a locked user of your account."
	DescribeDeleteUser   string = "Delete a locked user of your account and their home."
	DescribeSetAdmin     string = "Make a user of your account an admin or an ordinary user."
	ArgUser              string = "SSH user name in your account."

	DescribeGroups            string = "List your account's groups and their members."
	DescribePrograms          string = "List your account's protected programs."
	DescribeCreateGroup       string = "Create a group in your account."
	DescribeDeleteGroup       string = "Delete a hand-made group in your account."
	DescribeAddGroupMember    string = "Add a user to a group in your account."
	DescribeRemoveGroupMember string = "Remove a user from a group in your account."
	DescribeInstallProgram    string = "Install or upgrade a protected program from a file in your home directory."
	DescribeRemoveProgram     string = "Remove a protected program from your account."
	ArgGroup                  string = "Full group name, including the account prefix."
	ArgSourcePath             string = "Absolute source path under your home directory."
	ArgProgram                string = "Protected program name."
	ArgData                   string = "Data directory name shared by programs that use the same data."
	ArgDiscard                string = "Allow removal without a healthy backup when this is the last program using the data."
)

// Box-specific refusals.
const (
	LastKey   string = "you cannot remove your last key from the host"
	NotSelf   string = "you cannot lock, delete or demote yourself"
	OnlyAdmin string = "only an admin of your account can do that"

	NoGroup         string = "your account has no group by that name"
	ProgramGroup    string = "remove the program to delete its group"
	GroupLimit      string = "your account has reached its limit for hand-made groups"
	ProgramLimit    string = "your account has reached its limit for protected programs"
	NoProgram       string = "your account has no program by that name"
	ProgramRemoving string = "the program is being removed"
	DataChange      string = "an installed program keeps its data directory name"
	BackupUnhealthy string = "removing the last program using this data requires a healthy backup or discard"
	InvalidSource   string = "the source must be a file path under your home directory"
)

// Config supplies the record, event writer, and invite link base.
type Config struct {
	Store       *store.Store
	Telemetry   *telemetry.Writer
	AccountsURL func() (string, error)
}

// NoArgs marks a tool with no input members.
type NoArgs struct{}

// KeyArgs identifies a public key belonging to the caller.
type KeyArgs struct {
	Key string `json:"key" description:"OpenSSH public key, including its comment." mcp:"required"`
}

// UserArgs identifies a user in the caller's account.
type UserArgs struct {
	User string `json:"user" description:"SSH user name in your account." mcp:"required"`
}

// SetAdminArgs sets the admin flag of a user in the caller's account.
type SetAdminArgs struct {
	User  string `json:"user" description:"SSH user name in your account." mcp:"required"`
	Admin bool   `json:"admin" description:"Whether the user has account admin rights." mcp:"required"`
}

// GroupArgs identifies a group by its full name.
type GroupArgs struct {
	Name string `json:"name" description:"Full group name, including the account prefix." mcp:"required"`
}

// MemberArgs identifies a user and the group whose membership changes.
type MemberArgs struct {
	Group string `json:"group" description:"Full group name, including the account prefix." mcp:"required"`
	User  string `json:"user" description:"SSH user name in your account." mcp:"required"`
}

// InstallArgs identifies the source file, program, and optional data directory.
type InstallArgs struct {
	Path string  `json:"path" description:"Absolute source path under your home directory." mcp:"required"`
	Name string  `json:"name" description:"Protected program name." mcp:"required"`
	Data *string `json:"data" description:"Data directory name shared by programs that use the same data."`
}

// RemoveProgramArgs identifies a program and optionally permits discarding data.
type RemoveProgramArgs struct {
	Name    string `json:"name" description:"Protected program name." mcp:"required"`
	Discard *bool  `json:"discard" description:"Allow removal without a healthy backup when this is the last program using the data."`
}

// KeyList contains the caller's own public keys.
type KeyList struct {
	User string   `json:"user" mcp:"required"`
	Keys []string `json:"keys" mcp:"required"`
}

// User describes one user of the caller's account.
type User struct {
	User       string `json:"user" mcp:"required"`
	Admin      bool   `json:"admin" mcp:"required"`
	State      string `json:"state" mcp:"required"`
	Pending    bool   `json:"pending" mcp:"required"`
	LastSignIn string `json:"last_sign_in" mcp:"required"`
	Created    string `json:"created" mcp:"required"`
	CreatedBy  string `json:"created_by" mcp:"required"`
}

// UserList contains the users of the caller's account.
type UserList struct {
	Users []User `json:"users" mcp:"required"`
}

// GroupList contains the groups of the caller's account.
type GroupList struct {
	Groups []tools.Group `json:"groups" mcp:"required"`
}

// ProgramList contains the protected programs of the caller's account.
type ProgramList struct {
	Programs []tools.Program `json:"programs" mcp:"required"`
}
