package app

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"fold/internal/auditreq"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/httpx"
	"fold/internal/policy"
)

const (
	liveHeartbeat    = 15 * time.Second
	liveWriteTimeout = 30 * time.Second
)

// getLive streams zero-PII opaque wake frames over Server-Sent Events for an
// authorized viewer. Every viewer check matches the page it accompanies,
// missing or hidden resources answer identically with 404, and protected
// streams re-check policy before delivering each wake so revoked viewers never
// receive private activity signals.
func (a *App) getLive(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	uid := r.PathValue("uid")
	topic, ok := a.authorizeLive(w, r, kind, uid)
	if !ok {
		return
	}
	clientKey := httpx.ClientKey(a.cfg.Proxies.ClientIP(r))
	var ch <-chan struct{}
	var unsub func()
	if vStr := r.URL.Query().Get("v"); vStr != "" {
		if since, err := strconv.ParseUint(vStr, 10, 64); err == nil {
			ch, unsub, ok = a.live.SubscribeSince(clientKey, topic, since)
		} else {
			ch, unsub, ok = a.live.Subscribe(clientKey, topic)
		}
	} else {
		ch, unsub, ok = a.live.Subscribe(clientKey, topic)
	}
	if !ok {
		http.Error(w, "Too many live connections.", http.StatusTooManyRequests)
		return
	}
	defer unsub()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	writeFrame := func(frame string) bool {
		if err := rc.SetWriteDeadline(time.Now().Add(a.liveWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := io.WriteString(w, frame); err != nil {
			return false
		}
		if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		return true
	}
	if !writeFrame(": ok\n\n") {
		return
	}

	var stopping <-chan struct{}
	if a.maintenance != nil {
		stopping = a.maintenance.Stopping()
	}
	tick := time.NewTicker(a.liveHeartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-stopping:
			return
		case <-a.life.Done():
			return
		case <-a.live.Done():
			return
		case <-ch:
			if !a.stillAllowedLive(r, kind, uid) {
				return
			}
			if !writeFrame("data: " + strconv.FormatUint(a.live.Version(topic), 10) + "\n\n") {
				return
			}
		case <-tick.C:
			if !a.stillAllowedLive(r, kind, uid) {
				return
			}
			if !writeFrame(": keepalive\n\n") {
				return
			}
		}
	}
}

func (a *App) authorizeLive(w http.ResponseWriter, r *http.Request, kind, uid string) (string, bool) {
	switch kind {
	case "setup":
		if uid != "" {
			a.notFound(w, r)
			return "", false
		}
		switch a.readSetup(w, r, nil) {
		case setupUnavailable:
			return "", false
		case setupUnlocked:
			return "setup", true
		default:
			a.notFound(w, r)
			return "", false
		}
	case "export":
		if uid != "" {
			a.notFound(w, r)
			return "", false
		}
		if _, ok := a.adminPage(w, r, nil); !ok {
			return "", false
		}
		return "export", true
	case "audit":
		if uid == "" {
			a.notFound(w, r)
			return "", false
		}
		found := false
		_, ok := a.adminPage(w, r, func(q *sql.Tx, _ *pageFacts) error {
			_, err := auditreq.ByUID(r.Context(), q, uid)
			if errors.Is(err, auditreq.ErrGone) {
				return nil
			}
			if err != nil {
				return err
			}
			found = true
			return nil
		})
		if !ok {
			return "", false
		}
		if !found {
			a.notFound(w, r)
			return "", false
		}
		return "audit:" + uid, true
	case "attendance":
		if uid == "" {
			a.notFound(w, r)
			return "", false
		}
		f, ok := a.loadEvent(w, r, true, nil)
		if !ok {
			return "", false
		}
		if !f.takesAttendance(a.clock.Now()) {
			a.hidden(w, r, f.pageFacts)
			return "", false
		}
		return "attendance:" + f.date.UID, true
	case "date":
		if uid == "" {
			a.notFound(w, r)
			return "", false
		}
		f, ok := a.loadEvent(w, r, true, nil)
		if !ok {
			return "", false
		}
		return "date:" + f.date.UID, true
	default:
		a.notFound(w, r)
		return "", false
	}
}

// stillAllowedLive re-checks authorization before delivering a wake frame so a
// viewer whose access was revoked stops receiving activity signals at once.
func (a *App) stillAllowedLive(r *http.Request, kind, uid string) bool {
	if kind == "setup" {
		return a.validSetupCookie(r)
	}
	allowed := false
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		pf, err := a.load(r.Context(), r, q)
		if err != nil {
			return err
		}
		switch kind {
		case "export":
			allowed = pf.session != nil && policy.IsAdmin(pf.session.Person.Policy())
		case "audit":
			if pf.session == nil || !policy.IsAdmin(pf.session.Person.Policy()) {
				return nil
			}
			_, err := auditreq.ByUID(r.Context(), q, uid)
			if errors.Is(err, auditreq.ErrGone) {
				return nil
			}
			if err != nil {
				return err
			}
			allowed = true
		case "date", "attendance":
			f := eventFacts{pageFacts: pf}
			f.date, f.event, err = events.DateByUID(r.Context(), q, uid)
			if errors.Is(err, events.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if !f.event.ChurchWide() {
				f.group, err = groups.ByID(r.Context(), q, f.event.GroupID)
				if errors.Is(err, groups.ErrNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
			}
			if f.session != nil {
				if f.event.ChurchWide() {
					f.host, err = events.IsHost(r.Context(), q, f.event.ID, f.session.Person.ID)
				} else {
					f.rel, err = groups.RelOf(r.Context(), q, f.group.ID, f.session.Person.ID)
				}
				if err != nil {
					return err
				}
			}
			if !policy.CanSeeDate(f.viewer(), f.ev(), f.date.Visibility, f.group.Policy(), f.rel) {
				return nil
			}
			if kind == "attendance" {
				allowed = f.takesAttendance(a.clock.Now())
			} else {
				allowed = true
			}
		}
		return nil
	})
	return err == nil && allowed
}
