package standin

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"strings"
	"unicode"
)

const (
	meetFile = "meet"
	linkBase = "https://meet.example.com/"
	// solution names Google Meet among the kinds of conference.
	solution = "hangoutsMeet"
)

// The words the file meet can hold, saying how the making of links goes.
const (
	meetPending = "pending"
	meetFailed  = "failed"
	meetNone    = "none"
)

// The status codes of a request for a conference.
const (
	codePending = "pending"
	codeFailure = "failure"
	codeSuccess = "success"
)

// errLong means that an event would be longer than MaxFile.
var errLong = errors.New("standin: the event is too long")

// meet returns the word the file meet holds, empty when there is no such file
// or it holds anything else.
func (f folder) meet() (word string, err error) {
	info, err := f.root.Lstat(meetFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("standin: how links are made is not in a file")
	}
	file, err := f.root.Open(meetFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return onlyWord(file)
}

// onlyWord returns the one of meet's words that is all from holds, white space
// around it aside. It keeps no more than a word, however long from is.
func onlyWord(from io.Reader) (string, error) {
	reader := bufio.NewReader(from)
	var word strings.Builder
	ended := false
	for {
		r, _, err := reader.ReadRune()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if unicode.IsSpace(r) {
			ended = word.Len() > 0
			continue
		}
		if ended || word.Len() >= len(meetPending) {
			return "", nil
		}
		word.WriteRune(r)
	}
	switch word.String() {
	case meetPending, meetFailed, meetNone:
		return word.String(), nil
	}
	return "", nil
}

// asked returns the id of the conference request raw is, if it is one.
func asked(raw json.RawMessage) (id string, ok bool) {
	data := members(raw)
	request := members(data["createRequest"])
	key := members(request["conferenceSolutionKey"])
	id = text(request["requestId"])
	return id, len(data) == 1 && len(request) == 2 && len(key) == 1 && text(key["type"]) == solution && id != ""
}

// requested returns the id and the status code of the event's last request for
// a conference, each empty when it has none.
func requested(event map[string]json.RawMessage) (id, code string) {
	request := members(members(event["conferenceData"])["createRequest"])
	return text(request["requestId"]), text(members(request["status"])["statusCode"])
}

// ownLink returns the event's own Meet link, empty when it has none.
func ownLink(event map[string]json.RawMessage) string {
	if link := text(event["hangoutLink"]); link != "" {
		return link
	}
	var entries []json.RawMessage
	if json.Unmarshal(members(event["conferenceData"])["entryPoints"], &entries) != nil {
		return ""
	}
	for _, entry := range entries {
		if point := members(entry); text(point["entryPointType"]) == "video" {
			return text(point["uri"])
		}
	}
	return ""
}

// confer makes the conference for the request id on the event, as word says.
func confer(event map[string]json.RawMessage, id, word string) error {
	if word == meetNone {
		return nil
	}
	code := codeSuccess
	switch word {
	case meetPending:
		code = codePending
	case meetFailed:
		code = codeFailure
	}
	conference := map[string]any{"createRequest": map[string]any{
		"requestId":             id,
		"conferenceSolutionKey": map[string]string{"type": solution},
		"status":                map[string]string{"statusCode": code},
	}}
	delete(event, "hangoutLink")
	if code == codeSuccess {
		link := linkBase + id
		conference["entryPoints"] = []map[string]string{{"entryPointType": "video", "uri": link}}
		shown, err := json.Marshal(link)
		if err != nil {
			return err
		}
		event["hangoutLink"] = shown
	}
	data, err := json.Marshal(conference)
	event["conferenceData"] = data
	return err
}

// unsettled reports whether the event's conference is still being made.
func unsettled(event map[string]json.RawMessage) bool {
	id, code := requested(event)
	return id != "" && code == codePending && !deleted(event) && ownLink(event) == ""
}

// settle goes on with a conference still being made, as word says, and returns
// the event to store, nil when it is as it was.
func settle(event map[string]json.RawMessage, word string) ([]byte, error) {
	if word == meetNone || !unsettled(event) {
		return nil, nil
	}
	id, _ := requested(event)
	if err := confer(event, id, word); err != nil {
		return nil, err
	}
	return encode(event)
}

// change is what the scheduler's patch says.
type change struct {
	description json.RawMessage
	request     string
}

// changing returns the change body asks for, if it is the scheduler's patch.
func changing(body []byte) (change, bool) {
	sent := members(body)
	request, ok := asked(sent["conferenceData"])
	var description *string
	if !ok || len(sent) != 3 || string(sent["location"]) != "null" ||
		json.Unmarshal(sent["description"], &description) != nil || description == nil {
		return change{}, false
	}
	return change{sent["description"], request}, true
}

func (f folder) patch(id string, to change) answer {
	path, event, err := f.find(id)
	if err != nil {
		return refusal(err)
	}
	word, err := f.meet()
	if err != nil {
		return failed()
	}
	settled, err := settle(event, word)
	if err != nil {
		return refusal(err)
	}
	event["description"] = to.description
	delete(event, "location")
	if last, _ := requested(event); last != to.request {
		if err := confer(event, to.request, word); err != nil {
			return failed()
		}
	}
	patched, err := encode(event)
	if err != nil {
		// What was settled stands, whatever becomes of the patch.
		if settled != nil && f.replace(path, settled) != nil {
			return failed()
		}
		return refusal(err)
	}
	if err := f.replace(path, patched); err != nil {
		return failed()
	}
	return shown(id, event)
}

// putting returns the members body gives an event, if it is the scheduler's
// patch that has the event stand as the call is, deleted or not.
func putting(body []byte) (map[string]json.RawMessage, bool) {
	sent := members(body)
	for _, name := range []string{"summary", "description"} {
		var words *string
		if json.Unmarshal(sent[name], &words) != nil || words == nil {
			return nil, false
		}
	}
	for _, name := range []string{"start", "end"} {
		at := members(sent[name])
		if len(at) != 2 || string(at["date"]) != "null" || !moment(text(at["dateTime"])) {
			return nil, false
		}
		sent[name] = json.RawMessage(`{"dateTime":` + string(at["dateTime"]) + `}`)
	}
	return sent, len(sent) == 5 && string(sent["status"]) == statusConfirmed
}

// put gives the event those members and leaves its others, the link among them,
// as they are.
func (f folder) put(id string, to map[string]json.RawMessage) answer {
	path, event, err := f.find(id)
	if err != nil {
		return refusal(err)
	}
	maps.Copy(event, to)
	data, err := encode(event)
	if err != nil {
		return refusal(err)
	}
	if err := f.replace(path, data); err != nil {
		return failed()
	}
	return shown(id, event)
}

// shown answers with the event.
func shown(id string, event map[string]json.RawMessage) answer {
	var body bytes.Buffer
	if err := write(&body, id, event); err != nil {
		return failed()
	}
	return answer{http.StatusOK, body.Bytes()}
}

// refusal answers a request for an event that err kept from being done.
func refusal(err error) answer {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fault(http.StatusNotFound, "notFound")
	case errors.Is(err, errLong):
		return fault(http.StatusRequestEntityTooLarge, "uploadTooLarge")
	}
	return failed()
}
