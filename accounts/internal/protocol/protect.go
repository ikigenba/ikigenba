package protocol

import "encoding/json"

// The protect instruction's metadata key and the machine's outcome codes.
const (
	ProtectKey        = "ikigenba.accounts/protect"
	ProtectDone       = "done"
	ProtectNoFile     = "no_file"
	ProtectNotRegular = "not_regular"
	ProtectHardLinked = "hard_linked"
	ProtectFailed     = "failed"
)

// Protect instructs the daemon to protect one file in an account's bin.
type Protect struct {
	Account string         `json:"account"`
	GID     int64          `json:"gid"`
	UID     int64          `json:"uid"`
	Name    string         `json:"name"`
	Answers ProtectAnswers `json:"answers"`
}

// ProtectAnswers holds the tool result for each machine outcome.
type ProtectAnswers struct {
	Done       json.RawMessage `json:"done"`
	NoFile     json.RawMessage `json:"no_file"`
	NotRegular json.RawMessage `json:"not_regular"`
	HardLinked json.RawMessage `json:"hard_linked"`
	Failed     json.RawMessage `json:"failed"`
}
