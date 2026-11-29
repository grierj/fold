package mail

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Postmark is the default adapter: plain REST with a server token.
type Postmark struct {
	Token string
	From  string
	// Broadcast is the stream a Broadcast message goes on (R67); others go
	// on the transactional stream, "outbound".
	Broadcast string
	// API is Postmark's root; tests point it at a fake.
	API    string
	client *http.Client
}

// DefaultBroadcast is the name Postmark gives a server's broadcast stream.
const DefaultBroadcast = "broadcast"

func NewPostmark(token, from, broadcast string) *Postmark {
	return &Postmark{Token: strings.TrimSpace(token), From: from, Broadcast: cmp.Or(broadcast, DefaultBroadcast), API: "https://api.postmarkapp.com",
		client: &http.Client{Timeout: 15 * time.Second,
			// Never follow a redirect: it would send the token elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type postmarkEmail struct {
	From          string           `json:"From"`
	To            string           `json:"To"`
	ReplyTo       string           `json:"ReplyTo,omitempty"`
	Subject       string           `json:"Subject"`
	TextBody      string           `json:"TextBody"`
	HtmlBody      string           `json:"HtmlBody,omitempty"`
	Headers       []postmarkHeader `json:"Headers,omitempty"`
	MessageStream string           `json:"MessageStream"`
	Tag           string           `json:"Tag,omitempty"`
	// Set on every message, whatever the account's defaults, so no email
	// carries a tracking pixel or rewritten links (the privacy page says
	// there is no tracking).
	TrackOpens bool   `json:"TrackOpens"`
	TrackLinks string `json:"TrackLinks"`
}

type postmarkHeader struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

type postmarkResult struct {
	ErrorCode int    `json:"ErrorCode"`
	Message   string `json:"Message"`
	MessageID string `json:"MessageID"`
}

func (p *Postmark) Send(ctx context.Context, m Message) (string, error) {
	if err := check(m); err != nil {
		return "", err
	}
	if p.Token == "" {
		return "", refused{errors.New("mail: Postmark needs a server token")}
	}
	if !ValidAddress(p.From) {
		return "", refused{errors.New("mail: the From address is not one plain address")}
	}
	e := postmarkEmail{From: fromHeader(p.From, m.FromName), To: m.To, ReplyTo: m.ReplyTo, Subject: oneLine(m.Subject),
		TextBody: m.Text, HtmlBody: m.HTML, MessageStream: "outbound", Tag: m.Tag, TrackLinks: "None"}
	if m.Broadcast {
		e.MessageStream = p.Broadcast
	}
	for _, h := range extraHeaders(m) {
		if h[0] != "Reply-To" {
			e.Headers = append(e.Headers, postmarkHeader{h[0], h[1]})
		}
	}
	body, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.API+"/email", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Postmark-Server-Token", p.Token)
	resp, err := p.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("mail: could not reach Postmark: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var res postmarkResult
	jsonErr := json.Unmarshal(raw, &res)
	if resp.StatusCode == http.StatusOK && (jsonErr != nil || res.ErrorCode == 0) {
		// Postmark took it. An unreadable answer still means sent, so it is
		// never retried into a duplicate.
		return res.MessageID, nil
	}
	msg := res.Message
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	// 422 is a message Postmark will never take, 401 a bad token; 429 and
	// 5xx may clear up.
	return "", &SendError{Provider: "Postmark", Message: msg,
		Permanent: resp.StatusCode == http.StatusUnprocessableEntity || resp.StatusCode == http.StatusUnauthorized}
}

// Unsuppress lifts Postmark's stop on one address on the broadcast stream,
// which the person's own unsubscribe there put on it (R103). Postmark
// answers each address Deleted, also for one it was not stopping, or
// Failed with why. Any answer but Deleted is checked against the stream's
// own list of stops: an address not on it is what was asked for, and one
// still on it is a refusal. Only reaching Postmark, its limit and its own
// errors may clear up. Neither the address nor Postmark's words about it
// are in the error.
func (p *Postmark) Unsuppress(ctx context.Context, address string) error {
	if p.Token == "" {
		return refused{errors.New("mail: Postmark needs a server token")}
	}
	body, err := json.Marshal(map[string][]map[string]string{"Suppressions": {{"EmailAddress": address}}})
	if err != nil {
		return err
	}
	var res struct{ Suppressions []struct{ Status string } }
	ok, err := p.stopsCall(ctx, http.MethodPost, "/delete", bytes.NewReader(body), &res)
	if err != nil || (ok && len(res.Suppressions) == 1 && res.Suppressions[0].Status == "Deleted") {
		return err
	}
	var list struct {
		Suppressions []struct{ EmailAddress string }
	}
	ok, err = p.stopsCall(ctx, http.MethodGet, "/dump?"+url.Values{"EmailAddress": {address}}.Encode(), nil, &list)
	switch {
	case err != nil:
		return err
	case !ok:
		return &SendError{Provider: "Postmark", Message: "gave an unreadable list of the broadcast stream's stops"}
	}
	for _, s := range list.Suppressions {
		if strings.EqualFold(strings.TrimSpace(s.EmailAddress), address) {
			return &SendError{Provider: "Postmark", Message: "kept its stop on the broadcast stream", Permanent: true}
		}
	}
	return nil
}

// stopsCall is one request to the broadcast stream's suppressions, whose
// answer it reads into out, saying whether it could. An answer other than
// 200 is an error, for good unless it may clear up; an error never holds
// the request's address, which may name a person.
func (p *Postmark) stopsCall(ctx context.Context, method, path string, body io.Reader, out any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, method, p.API+"/message-streams/"+url.PathEscape(p.Broadcast)+"/suppressions"+path, body)
	if err != nil {
		return false, errors.New("mail: could not ask Postmark")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Postmark-Server-Token", p.Token)
	resp, err := p.client.Do(req)
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		return false, fmt.Errorf("mail: could not reach Postmark: %w", ue.Err)
	} else if err != nil {
		return false, errors.New("mail: could not reach Postmark")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, &SendError{Provider: "Postmark", Message: "answered " + resp.Status + " about the broadcast stream's stops",
			Permanent: resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) == nil, nil
}
