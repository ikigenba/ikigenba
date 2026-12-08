package machine

import (
	"context"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// Protect returns the simulated outcome associated with the requested name.
func (*Memory) Protect(_ context.Context, _ protocol.Account, name string) string {
	switch name {
	case protocol.ProtectNoFile, protocol.ProtectNotRegular, protocol.ProtectHardLinked, protocol.ProtectFailed:
		return name
	default:
		return protocol.ProtectDone
	}
}
