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
	"syscall"
	"time"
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
	// The statuses given to an event, as its file spells them.
	statusConfirmed = `"confirmed"`
	statusCancelled = `"cancelled"`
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
	return compact(to, event)
}

func compact(to *bytes.Buffer, event map[string]json.RawMessage) error {
	encoder := json.NewEncoder(to)
	// An escape is longer than what it stands for, and the list has a limit.
	encoder.SetEscapeHTML(false)
	return encoder.Encode(event)
}

// encode returns the event as its file holds it, or errLong.
func encode(event map[string]json.RawMessage) ([]byte, error) {
	var data bytes.Buffer
	if err := compact(&data, event); err != nil {
		return nil, err
	}
	stored := bytes.TrimSuffix(data.Bytes(), []byte("\n"))
	if len(stored) > MaxFile {
		return nil, errLong
	}
	return stored, nil
}

// list answers with every event, whenever it is: the Google client keeps those
// of the time it asked for.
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

// find reads the event id. An error matching fs.ErrNotExist means that there is
// no such event, whatever its file is.
func (f folder) find(id string) (path string, event map[string]json.RawMessage, err error) {
	path, ok := eventFile(id)
	if !ok {
		return "", nil, fs.ErrNotExist
	}
	event, err = f.event(path)
	if err == nil && event == nil {
		err = fs.ErrNotExist
	}
	return path, event, err
}

func (f folder) get(id string) answer {
	path, event, err := f.find(id)
	if err != nil {
		return refusal(err)
	}
	if unsettled(event) {
		word, err := f.meet()
		if err != nil {
			return failed()
		}
		settled, err := settle(event, word)
		if err != nil {
			return refusal(err)
		}
		if settled != nil && f.replace(path, settled) != nil {
			return failed()
		}
	}
	return shown(id, event)
}

// insert adds the event sent, with a conference for the request id.
func (f folder) insert(sent map[string]json.RawMessage, request string) answer {
	id := text(sent["id"])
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
	if !idForm.MatchString(id) {
		return fault(http.StatusBadRequest, "invalid")
	}
	word, err := f.meet()
	if err != nil {
		return failed()
	}
	delete(sent, "conferenceData")
	sent["status"] = json.RawMessage(statusConfirmed)
	if err := confer(sent, request, word); err != nil {
		return failed()
	}
	data, err := encode(sent)
	if err != nil {
		return refusal(err)
	}
	room, err := f.makeRoom()
	if err != nil {
		return failed()
	}
	if !room {
		return fault(http.StatusForbidden, "quotaExceeded")
	}
	err = f.store(path, data)
	if errors.Is(err, fs.ErrExist) {
		return fault(http.StatusConflict, "duplicate")
	}
	if err != nil {
		return failed()
	}
	return answer{http.StatusOK, data}
}

// makeRoom reports whether the calendar can take one more event. A full one
// gives up the event deleted longest ago, the least likely to be brought back.
func (f folder) makeRoom() (bool, error) {
	entries, err := f.entries(eventsDir, MaxEvents+1)
	if err != nil || len(entries) != MaxEvents {
		return len(entries) < MaxEvents, err
	}
	var oldest string
	var since time.Time
	for _, entry := range entries {
		path := eventsDir + "/" + entry.Name()
		event, err := f.event(path)
		if err != nil {
			return false, err
		}
		if !deleted(event) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return false, err
		}
		if oldest == "" || info.ModTime().Before(since) {
			oldest, since = path, info.ModTime()
		}
	}
	if oldest == "" {
		return false, nil
	}
	return true, f.root.Remove(oldest)
}

// deleted reports whether the event is one that was deleted.
func deleted(event map[string]json.RawMessage) bool {
	return text(event["status"]) == "cancelled"
}

// remove deletes an event as Google does, which keeps it as a cancelled one.
func (f folder) remove(id string) answer {
	path, event, err := f.find(id)
	if errors.Is(err, fs.ErrNotExist) || err == nil && deleted(event) {
		return fault(http.StatusGone, "deleted")
	}
	if err != nil {
		return failed()
	}
	event["status"] = json.RawMessage(statusCancelled)
	data, err := encode(event)
	if err != nil {
		return refusal(err)
	}
	if err := f.replace(path, data); err != nil {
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

// store writes a file that is not there yet. An error matching fs.ErrExist means
// another has the name.
func (f folder) store(path string, data []byte) error {
	return f.draft(data, func(draft string) error { return f.root.Link(draft, path) })
}

// replace writes a file in place of the one there.
func (f folder) replace(path string, data []byte) error {
	return f.draft(data, func(draft string) error { return f.root.Rename(draft, path) })
}

// draft writes a file beside its folder and then has name give it its name, so
// that nobody finds it half written.
func (f folder) draft(data []byte, name func(draft string) error) (err error) {
	draft := ".draft-" + rand.Text()
	file, err := f.root.OpenFile(draft, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if gone := f.root.Remove(draft); !errors.Is(gone, fs.ErrNotExist) {
			err = errors.Join(err, gone)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return name(draft)
}

// lock keeps every other client of the folder waiting, another process's too,
// until release is called.
func (f folder) lock() (release func(), err error) {
	dir, err := f.root.Open(".")
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	// Closing it ends the lock.
	return func() { _ = dir.Close() }, nil
}
