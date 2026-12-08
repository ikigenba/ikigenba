package box

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/tools"
	"github.com/ikigenba/ikigenba/accounts/internal/trail"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
)

func (cfg Config) protect(ctx context.Context, c identity.Caller, args ProtectArgs) (mcp.Result, error) {
	name := actor(c)
	if name == "" {
		return mcp.Result{}, errors.New(tools.NoUser)
	}
	if valid.FileName(args.Name) != nil {
		return mcp.Result{}, errors.New(InvalidFile)
	}
	p, err := cfg.Store.ProtectionAs(ctx, name)
	if err != nil {
		return mcp.Result{}, storeError(err, tools.NoUser)
	}
	if p.ProtectedUID == 0 {
		return mcp.Result{}, errors.New(NoProtectedUser)
	}

	instruction := protocol.Protect{Account: p.Account, GID: p.GID, UID: p.ProtectedUID, Name: args.Name, Answers: protectAnswers}
	result, err := protectResult(instruction)
	if err != nil {
		return mcp.Result{}, err
	}
	trail.ProgramProtectAsked(ctx, cfg.Telemetry, p.Account, p.Host, args.Name)
	return result, nil
}

// The six answers contain only fixed copy. MCP result constructors always
// marshal to valid JSON.
func resultBytes(result mcp.Result) json.RawMessage {
	wire, err := json.Marshal(result)
	if err != nil {
		panic(err)
	}
	return wire
}

var protectAnswers = protocol.ProtectAnswers{
	Done:       resultBytes(mcp.TextResult(ProtectDone)),
	NoFile:     resultBytes(mcp.ErrorResult(NoFile)),
	NotRegular: resultBytes(mcp.ErrorResult(NotRegular)),
	HardLinked: resultBytes(mcp.ErrorResult(HardLinked)),
	Failed:     resultBytes(mcp.ErrorResult(ProtectFailed)),
}

func protectResult(instruction protocol.Protect) (mcp.Result, error) {
	wire, err := json.Marshal(map[string]protocol.Protect{protocol.ProtectKey: instruction})
	if err != nil {
		return mcp.Result{}, err
	}
	result := resultBytes(mcp.ErrorResult(HostCannotProtect))
	result = append(result[:len(result)-1], `,"_meta":`...)
	result = append(result, wire...)
	result = append(result, '}')
	var out mcp.Result
	err = json.Unmarshal(result, &out)
	return out, err
}
