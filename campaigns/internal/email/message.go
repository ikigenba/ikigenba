package email

import (
	"bytes"
	"encoding/base64"
	"errors"
	htmltemplate "html/template"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/campaigns"
)

const (
	// boundary parts a message's two bodies. A quoted-printable body never
	// holds "=_", so no text can end its part early.
	boundary = "=_ikigenba_campaigns"
	// maxPlain is the longest subject left as it is; a header line holds 998
	// bytes at most.
	maxPlain = 900
	name     = "email"
)

var (
	text = template.Must(template.ParseFS(campaigns.Assets(), "email.txt"))
	page = htmltemplate.Must(htmltemplate.ParseFS(campaigns.Assets(), "email.html"))

	link = regexp.MustCompile(`\[([^\[\]]+)\]\((https://[^\s()]+)\)`)
)

// content is the data of both templates.
type content struct {
	Paragraphs     [][][]part
	UnsubscribeURL string
}

// part is a run of plain text, or a link's words and where they lead.
type part struct{ Text, URL string }

// compose writes the message to send.
func (s *Sender) compose(m Message, now time.Time) ([]byte, error) {
	from, err := address(s.cfg.Account)
	if err != nil {
		return nil, err
	}
	to, err := address(m.To)
	if err != nil {
		return nil, err
	}
	data := content{Paragraphs: paragraphs(m.Body), UnsubscribeURL: s.cfg.Page + "#e=" + url.QueryEscape(m.To)}
	var plain, html bytes.Buffer
	if err := text.ExecuteTemplate(&plain, name, data); err != nil {
		return nil, err
	}
	if err := page.ExecuteTemplate(&html, name, data); err != nil {
		return nil, err
	}

	var message bytes.Buffer
	for _, field := range [][2]string{
		{"From", from},
		{"To", to},
		{"Subject", encodeHeader(m.Subject)},
		{"Date", now.UTC().Format(time.RFC1123Z)},
		{"MIME-Version", "1.0"},
		{"Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": boundary})},
	} {
		message.WriteString(field[0] + ": " + field[1] + "\r\n")
	}
	message.WriteString("\r\n")
	parts := multipart.NewWriter(&message)
	if err := parts.SetBoundary(boundary); err != nil {
		return nil, err
	}
	if err := addPart(parts, "text/plain; charset=utf-8", plain.Bytes()); err != nil {
		return nil, err
	}
	if err := addPart(parts, "text/html; charset=utf-8", html.Bytes()); err != nil {
		return nil, err
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	return message.Bytes(), nil
}

func addPart(parts *multipart.Writer, contentType string, body []byte) error {
	w, err := parts.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {contentType},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return err
	}
	q := quotedprintable.NewWriter(w)
	if _, err := q.Write(body); err != nil {
		return err
	}
	return q.Close()
}

// paragraphs parts a body at its blank lines.
func paragraphs(body string) [][][]part {
	var all [][][]part
	open := false
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			open = false
			continue
		}
		if !open {
			all = append(all, nil)
			open = true
		}
		all[len(all)-1] = append(all[len(all)-1], parse(line))
	}
	return all
}

// parse parts a line at its links.
func parse(line string) []part {
	var parts []part
	end := 0
	for _, at := range link.FindAllStringSubmatchIndex(line, -1) {
		if at[0] > end {
			parts = append(parts, part{Text: line[end:at[0]]})
		}
		parts = append(parts, part{Text: line[at[2]:at[3]], URL: line[at[4]:at[5]]})
		end = at[1]
	}
	if end < len(line) {
		parts = append(parts, part{Text: line[end:]})
	}
	return parts
}

// address spells one bare address for a header, and refuses anything that
// would be read as more or as another.
func address(s string) (string, error) {
	a, err := mail.ParseAddress(s)
	if err != nil {
		return "", err
	}
	if a.Name != "" || a.Address != s {
		return "", errors.New("email: not a bare address")
	}
	return a.String(), nil
}

// encodeHeader spells a header's text so that it decodes to exactly s. Text
// that would itself be read as an encoded word is encoded too, which the
// standard encoder leaves as it is, and the words are folded one to a line.
func encodeHeader(s string) string {
	odd := func(r rune) bool { return r < ' ' || r > '~' }
	if len(s) <= maxPlain && !strings.Contains(s, "=?") && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, odd) {
		return s
	}
	const most = 45 // bytes a word of 75 characters holds in base64
	var words []string
	for len(s) > 0 {
		n := min(most, len(s))
		for n < len(s) && n > most-utf8.UTFMax && !utf8.RuneStart(s[n]) {
			n--
		}
		words = append(words, "=?utf-8?b?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, "\r\n ")
}
