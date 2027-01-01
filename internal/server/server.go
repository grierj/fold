// Package server starts everything: it reads the environment, opens the
// database, starts the job runner and the sign-in queue, and serves HTTP and
// the control socket.
package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"fold/internal/accounts"
	"fold/internal/announce"
	"fold/internal/app"
	"fold/internal/auditreq"
	"fold/internal/backup"
	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/export"
	"fold/internal/httpx"
	"fold/internal/keys"
	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/remind"
	"fold/internal/write"
)

type Env struct {
	SiteURL *url.URL
	DataDir string
	Listen  string
	Dev     bool
	Keys    *keys.Keys
	Proxies httpx.Proxies
}

// ReadEnv reads and checks the environment. Development mode refuses any
// setting that would put it on a public address, because its outbox shows
// sign-in links to whoever opens it.
func ReadEnv(get func(string) string) (Env, error) {
	e := Env{DataDir: get("DATA_DIR"), Listen: get("LISTEN"), Dev: get("DEV") == "1"}
	if e.DataDir == "" {
		e.DataDir = "/data"
	}
	site := get("SITE_URL")
	if site == "" && e.Dev {
		site = "http://localhost:8080"
	}
	u, err := url.Parse(site)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" && u.Path != "/" {
		return Env{}, errors.New("SITE_URL must be the site's address, like https://church.example.org")
	}
	u.Path = ""
	u.Host = strings.ToLower(u.Host) // browsers send the Origin in lower case
	e.SiteURL = u
	if e.Listen == "" {
		e.Listen = ":8080"
		if e.Dev {
			e.Listen = "127.0.0.1:8080"
		}
	}
	if e.Dev {
		host, _, err := net.SplitHostPort(e.Listen)
		if err != nil || !loopbackHost(host) || !loopbackHost(u.Hostname()) || u.Scheme != "http" {
			return Env{}, errors.New("DEV=1 runs only on this computer: LISTEN and SITE_URL must be localhost or 127.0.0.1, over http")
		}
	} else if u.Scheme != "https" {
		return Env{}, errors.New("SITE_URL must start with https:// (Caddy provides the certificate)")
	}
	if e.Proxies, err = httpx.ParseProxies(get("TRUSTED_PROXIES")); err != nil {
		return Env{}, err
	}
	secret := get("SECRET_KEY")
	if secret == "" && e.Dev {
		secret, err = devSecret(e.DataDir)
		if err != nil {
			return Env{}, fmt.Errorf("development key: %w", err)
		}
	}
	if secret == "" {
		return Env{}, errors.New("SECRET_KEY is not set. Make one with: openssl rand -hex 32")
	}
	if e.Keys, err = keys.Parse(secret, get("SECRET_KEY_PREVIOUS")); err != nil {
		return Env{}, err
	}
	return e, nil
}

func loopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// devSecret is a per-checkout secret for development, kept in the data folder.
func devSecret(dir string) (string, error) {
	p := filepath.Join(dir, "dev-secret.key")
	if b, err := os.ReadFile(p); err == nil {
		return strings.TrimSpace(string(b)), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var b [32]byte
	rand.Read(b[:])
	s := hex.EncodeToString(b[:])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return s, os.WriteFile(p, []byte(s+"\n"), 0o600)
}

func DBPath(dataDir string) string { return filepath.Join(dataDir, "app.db") }

// Lock holds DATA_DIR/server.lock for the life of the process, so two
// servers never share a database and an offline restore knows the server is
// stopped.
func Lock(dataDir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dataDir, "server.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another server is using this data folder")
	}
	return f, nil
}

type Opened struct {
	Writer *sql.DB
	Reader *db.Reader
	Exec   *write.Executor
	lock   *os.File
}

func (o *Opened) Close() {
	o.Reader.Close()
	o.Writer.Close()
	o.lock.Close()
}

// Open takes the lock, opens and migrates the database.
func Open(ctx context.Context, dataDir string, k *keys.Keys, c clock.Clock) (*Opened, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	l, err := Lock(dataDir)
	if err != nil {
		return nil, err
	}
	w, err := db.OpenWriter(DBPath(dataDir))
	if err != nil {
		l.Close()
		return nil, err
	}
	have, err := db.Version(ctx, w)
	if err == nil && have > 0 && have < db.Latest() {
		_, err = backup.BeforeMigrate(ctx, w, dataDir, c.Now(), have)
	}
	if err == nil {
		err = db.Migrate(ctx, w)
	}
	// Anyone on the erased list whom a database put back by hand still holds is
	// erased again before anything reads it.
	e := write.New(w, c, k)
	if err == nil {
		err = accounts.EraseListed(ctx, e, accounts.ErasedListIn(dataDir))
	}
	if err != nil {
		w.Close()
		l.Close()
		return nil, err
	}
	r, err := db.OpenReader(DBPath(dataDir))
	if err != nil {
		w.Close()
		l.Close()
		return nil, err
	}
	return &Opened{Writer: w, Reader: r, Exec: e, lock: l}, nil
}

// Serve runs until ctx ends.
func Serve(ctx context.Context, env Env, log *slog.Logger) error {
	c := clock.Real{}
	o, err := Open(ctx, env.DataDir, env.Keys, c)
	if err != nil {
		return err
	}
	defer o.Close()
	if err := backup.ClearRestoreStaging(env.DataDir); err != nil {
		log.Error("could not delete files left by an interrupted restore", "err", err)
	}
	if env.Keys.Rotating() {
		if err := o.Exec.Run(ctx, write.System(), Reseal{}); err != nil {
			return fmt.Errorf("resealing settings with the new secret: %w", err)
		}
		log.Info("settings and second-factor secrets resealed with the new SECRET_KEY; SECRET_KEY_PREVIOUS can be removed")
	}
	if err := backup.PruneRestoreCopies(env.DataDir, c.Now()); err != nil {
		log.Error("could not delete expired copies from offline restores. The hourly cleanup tries again", "err", err)
	}
	clearExportsOwed(ctx, o.Exec, env.DataDir, env.Keys, log)
	var outbox *mail.Outbox
	if env.Dev {
		outbox = &mail.Outbox{}
	}
	if err := o.Exec.Run(ctx, write.System(), accounts.Birthdays{}); err != nil {
		return err
	}
	queue := accounts.NewQueue(o.Exec, log)
	runner := write.NewRunner(o.Exec, log)
	RegisterJobs(runner, JobDeps{Exec: o.Exec, Reader: o.Reader, Keys: env.Keys, SiteURL: env.SiteURL.String(),
		Outbox: outbox, Dev: env.Dev, Clock: c, DataDir: env.DataDir, Log: log})

	ctrl := &control{env: env, exec: o.Exec, reader: o.Reader, log: log}
	maintenance := &maintenance{ctrl: ctrl, queue: queue, runner: runner}
	ctrl.maintenance = maintenance
	a, err := app.New(app.Config{SiteURL: env.SiteURL, Dev: env.Dev, Proxies: env.Proxies},
		app.Deps{Reader: o.Reader, Exec: o.Exec, Queue: queue, Keys: env.Keys, Clock: c, Log: log, Outbox: outbox, DataDir: env.DataDir, Maintenance: maintenance})
	if err != nil {
		return err
	}
	ctrl.app, ctrl.unlock = a, a.ClearCodeLock
	if err := errors.Join(ctrl.announceSetup(ctx), ctrl.warnNoAdmin(ctx)); err != nil {
		return err
	}
	ln, err := ctrl.listen()
	if err != nil {
		return err
	}
	maintenance.run()
	controlServer := ctrl.server()

	srv := httpServer(env.Listen, a.Handler(), log)
	errs := make(chan error, 2)
	go func() { errs <- controlServer.Serve(ln) }()
	go func() { errs <- srv.ListenAndServe() }()
	log.Info("listening", "addr", env.Listen, "site", env.SiteURL.String(), "dev", env.Dev)
	select {
	case err = <-errs:
	case <-ctx.Done():
	}
	shut, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	return errors.Join(err, maintenance.shutdown(shut, srv, controlServer))
}

func httpServer(addr string, handler http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// clearExportsOwed deletes the church's data waiting that an erasure owes,
// at start. A failure is logged and left owed for the hourly cleanup: the
// file is sealed and cannot be downloaded, and a site down is worse.
func clearExportsOwed(ctx context.Context, e *write.Executor, dataDir string, k *keys.Keys, log *slog.Logger) {
	store := export.NewStore(dataDir, k)
	if err := store.ClearOwed(ctx, e); err != nil {
		log.Error("could not delete the church's data waiting after an erasure; the hourly cleanup tries again. Let the server's user delete the files in this folder",
			"folder", store.Dir, "err", err)
	}
}

type JobDeps struct {
	Exec    *write.Executor
	Reader  *db.Reader
	Keys    *keys.Keys
	SiteURL string
	Outbox  *mail.Outbox
	Dev     bool
	Clock   clock.Clock
	DataDir string
	Log     *slog.Logger
	// PostmarkAPI is Postmark's root for its API beyond sending; "" is
	// Postmark's own. Tests point it at a fake.
	PostmarkAPI string
}

// RegisterJobs adds every job handler and schedule to the runner. Tests call
// it too, so they run the same jobs as the server.
func RegisterJobs(r *write.Runner, d JobDeps) {
	(&accounts.Mailer{Exec: d.Exec, Log: d.Log, Reader: d.Reader, Keys: d.Keys, SiteURL: d.SiteURL, Outbox: d.Outbox, Dev: d.Dev, Clock: d.Clock, PostmarkAPI: d.PostmarkAPI}).Register(r)
	(&backup.Jobs{Exec: d.Exec, Reader: d.Reader, DataDir: d.DataDir, SiteURL: d.SiteURL, Outbox: d.Outbox, Dev: d.Dev, Log: d.Log}).Register(r)
	r.Handle(notices.JobCleanup, notices.Cleanup(d.Exec))
	announce.Handlers(d.Exec, r)
	r.Handle(accounts.JobInvitationCleanup, accounts.CleanupInvitations(d.Exec))
	// The hourly cleanup also expires offline restore copies and downloads,
	// and moves on any request for the audit log that is due.
	store, links := export.NewStore(d.DataDir, d.Keys), accounts.CleanupLinks(d.Exec)
	audits := auditreq.Jobs{Exec: d.Exec, Reader: d.Reader, Store: auditreq.NewStore(d.DataDir, d.Keys)}
	audits.Register(r)
	r.Handle(accounts.JobLinkCleanup, func(ctx context.Context, j write.Job) error {
		now := d.Clock.Now()
		return errors.Join(backup.PruneRestoreCopies(d.DataDir, now), store.Sweep(now),
			store.ClearOwed(ctx, d.Exec), audits.Hourly(ctx), links(ctx, j))
	})
	export.Jobs{Exec: d.Exec, Reader: d.Reader, Store: store}.Register(r)
	accounts.ImportHandlers(d.Exec, r)
	r.Every(write.Recurring{Kind: accounts.JobLinkCleanup, Next: func(now time.Time) time.Time {
		return nextHourAt(now, 20)
	}})
	r.Every(write.Recurring{Kind: accounts.JobInvitationCleanup, Next: func(now time.Time) time.Time {
		return nextDailyUTC(now, 5, 30)
	}})
	r.Every(write.Recurring{Kind: notices.JobCleanup, Next: func(now time.Time) time.Time {
		return nextDailyUTC(now, 5, 0)
	}})
	// Midnight falls on a quarter hour in all current IANA church zones.
	const birthdays = "teens.birthdays"
	r.Handle(birthdays, func(ctx context.Context, _ write.Job) error {
		return d.Exec.Run(ctx, write.System(), accounts.Birthdays{})
	})
	r.Every(write.Recurring{Kind: birthdays, Next: func(now time.Time) time.Time { return now.Truncate(15 * time.Minute).Add(15 * time.Minute) }})
	remind.Handlers(d.Exec, r)
	r.Every(write.Recurring{Kind: remind.JobSweep, Next: remind.Next})
	r.Handle(events.JobRoomDeadlines, events.RoomDeadlines(d.Exec))
	r.Every(write.Recurring{Kind: events.JobRoomDeadlines, Next: func(now time.Time) time.Time { return now.Truncate(time.Minute).Add(time.Minute) }})
	r.Handle(events.JobRoomSummary, events.RoomSummary(d.Exec))
	r.Every(write.Recurring{Kind: events.JobRoomSummary, Next: func(now time.Time) time.Time { return now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour) }})
	r.Handle(events.JobExtend, events.Extend(d.Exec))
	r.Every(write.Recurring{Kind: events.JobExtend, Next: func(now time.Time) time.Time {
		return nextDailyUTC(now, 4, 30)
	}})
}

func nextHourAt(now time.Time, minute int) time.Time {
	next := now.UTC().Truncate(time.Hour).Add(time.Duration(minute) * time.Minute)
	if !next.After(now) {
		next = next.Add(time.Hour)
	}
	return next
}

func nextDailyUTC(now time.Time, hour, minute int) time.Time {
	t := now.UTC()
	next := time.Date(t.Year(), t.Month(), t.Day(), hour, minute, 0, 0, time.UTC)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
