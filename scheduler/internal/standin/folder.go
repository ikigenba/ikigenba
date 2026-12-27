package standin

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const (
	eventsDir = "events"
	mailsDir  = "mails"
	eventEnd  = ".json"
	mailEnd   = ".eml"
	// maxName is the longest a file's name can be.
	maxName = 255
	// idRoom is the most that naming an event by its file adds to it: every
	// byte of the name escaped, and what stands around it.
	idRoom = 6*maxName + 16
	// lastMail is the highest number six digits hold.
	lastMail = 999999
)

var (
	idForm   = regexp.MustCompile(`^[0-9a-v]{5,64}$`)
	mailForm = regexp.MustCompile(`^[0-9]{6}\.eml$`)
)

// folder is the calendar and the messages. Nothing in it reaches outside root,
// whatever a name or a link says.
type folder struct{ root *os.Root }

// eventFile returns the path of the file the event id has, if one can.
func eventFile(id string) (string, bool) {
	name := id + eventEnd
	return eventsDir + "/" + name, id != "" && len(name) <= maxName && !strings.ContainsAny(id, "/\x00")
}

// event reads the event at path: nil when what is there is none, and an error
// matching fs.ErrNotExist when nothing is. Only a regular file is opened, since
// opening a pipe would wait for its other end.
func (f folder) event(path string) (map[string]json.RawMessage, error) {
	info, err := f.root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxFile {
		return nil, nil
	}
	file, err := f.root.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxFile+1))
	if err != nil || len(data) > MaxFile {
		return nil, err
	}
	return members(data), nil
}

// write appends the event as JSON, its id that of its file.
func write(to *bytes.Buffer, id string, event map[string]json.RawMessage) error {
	name, err := json.Marshal(id)
	if err != nil {
		return err
	}
	event["id"] = name
	encoder := json.NewEncoder(to)
	// An escape is longer than what it stands for, and the list has a limit.
	encoder.SetEscapeHTML(false)
	return encoder.Encode(event)
}

func (f folder) list() answer {
	entries, err := f.entries(eventsDir, MaxEvents+1)
	if err != nil || len(entries) > MaxEvents {
		return failed()
	}
	var page bytes.Buffer
	// Reserved whole, because a buffer that grows holds what it has twice.
	page.Grow(len(entries)*(MaxFile+idRoom) + idRoom)
	page.WriteString(`{"items":[`)
	first := true
	for _, entry := range entries {
		id, named := strings.CutSuffix(entry.Name(), eventEnd)
		path, ok := eventFile(id)
		if !named || !ok {
			return failed()
		}
		event, err := f.event(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || event == nil {
			return failed()
		}
		if !first {
			page.WriteByte(',')
		}
		first = false
		if err := write(&page, id, event); err != nil {
			return failed()
		}
	}
	page.WriteString(`]}`)
	return answer{http.StatusOK, page.Bytes()}
}

// entries reads at most limit of a folder's entries, so that a folder with too
// many is not read whole.
func (f folder) entries(name string, limit int) ([]fs.DirEntry, error) {
	dir, err := f.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(limit)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return entries, err
}

func (f folder) get(id string) answer {
	path, ok := eventFile(id)
	if !ok {
		return fault(http.StatusNotFound, "notFound")
	}
	event, err := f.event(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && event == nil {
		return fault(http.StatusNotFound, "notFound")
	}
	if err != nil {
		return failed()
	}
	var body bytes.Buffer
	if err := write(&body, id, event); err != nil {
		return failed()
	}
	return answer{http.StatusOK, body.Bytes()}
}

func (f folder) insert(id string, sent []byte) answer {
	path, ok := eventFile(id)
	if ok {
		event, err := f.event(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil || event == nil:
			// What is in the way was put there by hand and is not lost.
			return failed()
		default:
			return fault(http.StatusConflict, "duplicate")
		}
	}
	switch {
	case !idForm.MatchString(id):
		return fault(http.StatusBadRequest, "invalid")
	case len(sent) > MaxFile:
		return fault(http.StatusRequestEntityTooLarge, "uploadTooLarge")
	}
	entries, err := f.entries(eventsDir, MaxEvents)
	if err != nil {
		return failed()
	}
	if len(entries) >= MaxEvents {
		return fault(http.StatusForbidden, "quotaExceeded")
	}
	err = f.store(path, sent)
	if errors.Is(err, fs.ErrExist) {
		return fault(http.StatusConflict, "duplicate")
	}
	if err != nil {
		return failed()
	}
	return answer{http.StatusOK, sent}
}

func (f folder) remove(id string) answer {
	path, ok := eventFile(id)
	if !ok {
		return fault(http.StatusGone, "deleted")
	}
	info, err := f.root.Lstat(path)
	if err == nil && info.Mode().IsRegular() {
		err = f.root.Remove(path)
	} else if err == nil {
		err = fs.ErrNotExist
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fault(http.StatusGone, "deleted")
	}
	if err != nil {
		return failed()
	}
	return answer{status: http.StatusNoContent}
}

func (f folder) mail(message []byte) answer {
	if len(message) > MaxFile {
		return fault(http.StatusRequestEntityTooLarge, "uploadTooLarge")
	}
	_, _, highest, err := f.mails()
	if err != nil || highest >= lastMail {
		return failed()
	}
	if err := f.store(mailFile(highest+1), message); err != nil {
		return failed()
	}
	// One pass for each message over the limit keeps none of the names.
	for {
		count, lowest, _, err := f.mails()
		if err != nil {
			return failed()
		}
		if count <= MaxMails {
			return object(http.StatusOK, struct{}{})
		}
		if err := f.root.Remove(mailFile(lowest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return failed()
		}
	}
}

func mailFile(n int) string { return fmt.Sprintf("%s/%06d%s", mailsDir, n, mailEnd) }

// mails counts the messages and finds the lowest one's number and the highest
// number taken, 0 when there is none.
func (f folder) mails() (count, lowest, highest int, err error) {
	dir, err := f.root.Open(mailsDir)
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = dir.Close() }()
	for {
		entries, err := dir.ReadDir(MaxMails)
		for _, entry := range entries {
			if !mailForm.MatchString(entry.Name()) {
				continue
			}
			n, err := strconv.Atoi(strings.TrimSuffix(entry.Name(), mailEnd))
			if err != nil {
				return 0, 0, 0, err
			}
			highest = max(highest, n)
			if !entry.Type().IsRegular() {
				continue
			}
			if count == 0 || n < lowest {
				lowest = n
			}
			count++
		}
		if errors.Is(err, io.EOF) {
			return count, lowest, highest, nil
		}
		if err != nil {
			return 0, 0, 0, err
		}
	}
}

// store writes a file that is not there yet. It is written beside its folder
// and then given its name, so that nobody finds it half written, and an error
// matching fs.ErrExist means another has the name.
func (f folder) store(path string, data []byte) (err error) {
	draft := ".draft-" + rand.Text()
	file, err := f.root.OpenFile(draft, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.root.Remove(draft)) }()
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return f.root.Link(draft, path)
}
