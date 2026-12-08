package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

const (
	protectMember = `"` + protocol.ProtectKey + `"`
	resultMember  = `"result"`
	contentMember = `"content"`
	errorMember   = `"isError"`
	metaMember    = `"_meta"`
)

// protectWork tracks a call that may briefly outlive its connection if a
// filesystem operation cannot be interrupted.
type protectWork struct {
	done <-chan struct{}
}

func (w *protectWork) call(ctx context.Context, run func() string) string {
	done := make(chan struct{})
	w.done = done
	outcome := make(chan string, 1)
	go func() {
		defer close(done)
		outcome <- run()
	}()
	select {
	case code := <-outcome:
		return code
	case <-ctx.Done():
		return protocol.ProtectFailed
	}
}

func (r *reconciler) protectAnswer(ctx context.Context, body []byte, state *protocol.DesiredState, uid int64, work *protectWork) []byte {
	// The relay already checked the JSON grammar. Ordinary replies need no
	// member scan unless they might contain the instruction.
	if !bytes.Contains(body, []byte(protectMember)) {
		return body
	}
	result := jsonMember(body, resultMember)
	meta := jsonMember(result, metaMember)
	raw := jsonMember(meta, protectMember)
	if raw == nil || jsonMember(result, contentMember) == nil || jsonMember(result, errorMember) == nil ||
		!uniqueMembers(body) || !uniqueMembers(result) || !uniqueMembers(meta) {
		return body
	}
	var p protocol.Protect
	if json.Unmarshal(raw, &p) != nil || valid.FileName(p.Name) != nil || p.GID <= 0 || p.UID <= 0 {
		return body
	}
	answers := map[string]json.RawMessage{
		protocol.ProtectDone: p.Answers.Done, protocol.ProtectNoFile: p.Answers.NoFile,
		protocol.ProtectNotRegular: p.Answers.NotRegular, protocol.ProtectHardLinked: p.Answers.HardLinked,
		protocol.ProtectFailed: p.Answers.Failed,
	}
	parts := make(map[string]protectResult, len(answers))
	for code, answer := range answers {
		content, isError := answerMembers(answer)
		if content == nil {
			return body
		}
		parts[code] = protectResult{content, isError}
	}

	code := protocol.ProtectFailed
	if a, ok := protectAccount(state, uid, p); ok && ctx.Err() == nil {
		name := p.Name
		code = work.call(ctx, func() string {
			return r.cfg.Machine.Protect(ctx, a, name)
		})
	}
	answer, ok := parts[code]
	if !ok {
		answer = parts[protocol.ProtectFailed]
	}
	return swapProtectResult(body, result, meta, answer)
}

func protectAccount(state *protocol.DesiredState, uid int64, p protocol.Protect) (protocol.Account, bool) {
	member := slices.ContainsFunc(state.Users, func(u protocol.User) bool {
		return u.UID == uid && u.State == protocol.UserActive && u.Account == p.Account
	})
	if member {
		for _, a := range state.Accounts {
			if a.Slug == p.Account && a.State == protocol.AccountActive && a.GID == p.GID && a.ProtectedUID == p.UID {
				return a, true
			}
		}
	}
	return protocol.Account{}, false
}

type protectResult struct {
	content []byte
	isError []byte
}

func swapProtectResult(body, result, meta []byte, answer protectResult) []byte {
	out := make([]byte, 0, len(body))
	return rewriteMembers(out, body, func(out, name, value []byte) []byte {
		if string(name) != resultMember {
			return appendMember(out, name, value)
		}
		out = append(out, name...)
		out = append(out, ':')
		return rewriteMembers(out, result, func(out, name, value []byte) []byte {
			switch string(name) {
			case contentMember:
				return appendMember(out, name, answer.content)
			case errorMember:
				if answer.isError == nil {
					return out
				}
				return appendMember(out, name, answer.isError)
			case metaMember:
				start := len(out)
				out = append(out, name...)
				out = append(out, ':')
				beforeMeta := len(out)
				out = rewriteMembers(out, meta, func(out, key, value []byte) []byte {
					if string(key) == protectMember {
						return out
					}
					return appendMember(out, key, value)
				})
				if len(out)-beforeMeta == len("{}") {
					return out[:start]
				}
				return out
			default:
				return appendMember(out, name, value)
			}
		})
	})
}

func appendMember(out, name, value []byte) []byte {
	out = append(out, name...)
	out = append(out, ':')
	return append(out, value...)
}

func rewriteMembers(out, object []byte, appendValue func(out, name, value []byte) []byte) []byte {
	out = append(out, '{')
	start := len(out)
	for name, value := range jsonMembers(object) {
		before := len(out)
		if before > start {
			out = append(out, ',')
		}
		payload := len(out)
		out = appendValue(out, name, value)
		if len(out) == payload {
			out = out[:before]
		}
	}
	return append(out, '}')
}

func jsonMember(object []byte, want string) []byte {
	for name, value := range jsonMembers(object) {
		if string(name) == want {
			return value
		}
	}
	return nil
}

func answerMembers(object []byte) (content, isError []byte) {
	for name, value := range jsonMembers(object) {
		switch memberName(name) {
		case "content":
			content = value
		case "isError":
			isError = value
		}
	}
	return content, isError
}

func uniqueMembers(object []byte) bool {
	// Sort offsets rather than retaining decoded keys or a map of members.
	// An object needs at least five bytes per member; each offset needs four.
	count := 0
	for range jsonMembers(object) {
		count++
	}
	if count < 2 {
		return true
	}
	offsets := make([]uint32, 0, count)
	rest := object[1:]
	for range count {
		rest = bytes.TrimLeft(rest, " \t")
		offset := len(object) - len(rest)
		if offset < 0 || offset >= protocol.MaxBoxAnswer {
			return false
		}
		offsets = append(offsets, uint32(offset))
		_, _, rest = nextJSONMember(rest)
	}
	key := func(offset uint32) []byte {
		raw := object[offset:]
		return raw[:jsonStringLen(raw)]
	}
	compare := func(a, b uint32) int {
		left, right := key(a), key(b)
		if simpleMemberName(left) && simpleMemberName(right) {
			return bytes.Compare(left[1:len(left)-1], right[1:len(right)-1])
		}
		return strings.Compare(memberName(left), memberName(right))
	}
	slices.SortFunc(offsets, compare)
	for i := 1; i < len(offsets); i++ {
		if compare(offsets[i-1], offsets[i]) == 0 {
			return false
		}
	}
	return true
}

func memberName(raw []byte) string {
	if simpleMemberName(raw) {
		return string(raw[1 : len(raw)-1])
	}
	var name string
	_ = json.Unmarshal(raw, &name) // The entire body was already validated.
	return name
}

func simpleMemberName(raw []byte) bool {
	return !bytes.ContainsRune(raw, '\\') && utf8.Valid(raw)
}

// jsonMembers walks the names and values in an already validated JSON object.
// Its slices contain the original bytes, without outer whitespace.
func jsonMembers(object []byte) func(func(name, value []byte) bool) {
	return func(yield func(name, value []byte) bool) {
		if len(object) == 0 || object[0] != '{' {
			return
		}
		rest := bytes.TrimLeft(object[1:], " \t")
		for rest[0] != '}' {
			name, value, next := nextJSONMember(rest)
			if !yield(name, value) {
				return
			}
			rest = bytes.TrimLeft(next, " \t")
		}
	}
}

func nextJSONMember(rest []byte) (name, value, next []byte) {
	end := jsonStringLen(rest)
	name = rest[:end]
	colon := bytes.TrimLeft(rest[end:], " \t")
	rest = bytes.TrimLeft(colon[1:], " \t")
	end = jsonValueLen(rest)
	value = rest[:end]
	next = bytes.TrimLeft(rest[end:], " \t")
	if next[0] == ',' {
		next = next[1:]
	}
	return name, value, next
}

func jsonStringLen(raw []byte) int {
	for i := 1; ; i++ {
		switch raw[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
}

func jsonValueLen(raw []byte) int {
	switch raw[0] {
	case '"':
		return jsonStringLen(raw)
	case '{', '[':
		depth := 1
		for i := 1; ; i++ {
			switch raw[i] {
			case '"':
				i += jsonStringLen(raw[i:]) - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
	default:
		return bytes.IndexAny(raw, ",} \t")
	}
}
