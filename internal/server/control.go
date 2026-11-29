package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"fold/internal/accounts"
	"fold/internal/app"
	"fold/internal/backup"
	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/settings"
	"fold/internal/write"
)

// The control socket lets the operator's commands (fold backup, fold
// restore, fold setup-code, fold clear-bounce, fold change-email, fold
// reset-second-factor, fold make-admin) reach the running server, so a restore happens
// inside the one writer. It is a Unix socket in the data folder, readable
// only by the server's own user: reaching it already means being on the
// server with the data folder's owner's rights.

func socketPath(dataDir string) string { return filepath.Join(dataDir, "control.sock") }

type control struct {
	env    Env
	exec   *write.Executor
	reader *db.Reader
	app    *app.App
	log    *slog.Logger
	unlock func(personUID string) // lifts an account's code lock, in the server's memory (R88)
}

func (c *control) listen() (net.Listener, error) {
	p := socketPath(c.env.DataDir)
	os.Remove(p) // a stale socket from a crash; the lock says we are the only server
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(p, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (c *control) serve(ln net.Listener) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /backups", func(w http.ResponseWriter, r *http.Request) {
		list, err := backup.List(c.env.DataDir)
		reply(w, list, err)
	})
	mux.HandleFunc("POST /backup", func(w http.ResponseWriter, r *http.Request) {
		m, err := backup.Take(r.Context(), c.exec, c.env.DataDir)
		reply(w, m, err)
	})
	mux.HandleFunc("POST /restore", func(w http.ResponseWriter, r *http.Request) {
		m, err := backup.Restore(r.Context(), c.exec, c.env.DataDir, r.URL.Query().Get("name"))
		if err == nil {
			c.log.Warn("restored from a backup; every session ended and every link expired but unsubscribe links; email choices made since the backup are lost", "backup", m.Name)
			err = errors.Join(c.announceSetup(r.Context()), c.warnNoAdmin(r.Context()))
		}
		reply(w, m, err)
	})
	mux.HandleFunc("GET /setup-code", func(w http.ResponseWriter, r *http.Request) {
		code, err := c.setupCode(r.Context())
		reply(w, code, err)
	})
	// The address comes in the body, so it is in no path, and is written
	// to no log (R69).
	mux.HandleFunc("POST /clear-bounce", func(w http.ResponseWriter, r *http.Request) {
		var in ClearBounce
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil {
			reply(w, nil, errors.New("the request could not be read"))
			return
		}
		cmd := &notices.ClearAddress{Address: in.Email}
		err := c.exec.Run(r.Context(), write.System(), cmd)
		reply(w, Cleared{Cleared: cmd.Cleared}, err)
	})
	// As clear-bounce, the addresses come in the body. The answer is the
	// same whether or not an account has the old one (R86).
	mux.HandleFunc("POST /change-email", func(w http.ResponseWriter, r *http.Request) {
		var in ChangeEmail
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil {
			reply(w, nil, errors.New("the request could not be read"))
			return
		}
		err := c.exec.Run(r.Context(), write.System(), accounts.ServerEmailChange{Old: in.Old, New: in.New})
		reply(w, struct{}{}, err)
	})
	// As change-email: the address in the body, and the same answer
	// whether or not anyone has an authenticator app under it (R84).
	mux.HandleFunc("POST /reset-second-factor", func(w http.ResponseWriter, r *http.Request) {
		var in ClearBounce
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil {
			reply(w, nil, errors.New("the request could not be read"))
			return
		}
		cmd := &accounts.ServerResetSecondFactor{Email: in.Email}
		err := c.exec.Run(r.Context(), write.System(), cmd)
		if err == nil && cmd.UID != "" {
			c.unlock(cmd.UID)
		}
		reply(w, struct{}{}, err)
	})
	// As reset-second-factor: the address in the body, and the same answer
	// whether or not an active member has it.
	mux.HandleFunc("POST /make-admin", func(w http.ResponseWriter, r *http.Request) {
		var in ClearBounce
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil {
			reply(w, nil, errors.New("the request could not be read"))
			return
		}
		reply(w, struct{}{}, c.exec.Run(r.Context(), write.System(), accounts.ServerMakeAdmin{Email: in.Email}))
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	srv.Serve(ln)
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(v)
}

// announceSetup prints the setup code to the log while setup is not done.
func (c *control) announceSetup(ctx context.Context) error {
	code, err := c.setupCode(ctx)
	if err != nil || code == "" {
		return err
	}
	c.log.Warn("setup is not finished; open the site and enter this setup code", "setup_code", code, "url", c.env.SiteURL.String()+"/setup")
	return nil
}

// warnNoAdmin says in the log when setup is done but no active admin is
// left, as when a restore erased the last one again, and how to make one.
func (c *control) warnNoAdmin(ctx context.Context) error {
	var none bool
	err := c.reader.Read(ctx, func(q *sql.Tx) error {
		done, err := accounts.IsSetupDone(ctx, q)
		if err != nil || !done {
			return err
		}
		return q.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM people WHERE is_admin = 1 AND status = 'active')`).Scan(&none)
	})
	if none {
		c.log.Warn("the site has no administrator; make an active member one with: docker compose exec app /fold make-admin THEIR-EMAIL")
	}
	return err
}

// setupCode is the current code while setup is not done, and "" after.
func (c *control) setupCode(ctx context.Context) (string, error) {
	var done bool
	err := c.reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		done, err = accounts.IsSetupDone(ctx, q)
		return err
	})
	if err != nil || done {
		return "", err
	}
	return c.app.SetupCode(), nil
}

// ClearBounce is fold clear-bounce's request, and Cleared its answer. Fold
// reset-second-factor and fold make-admin send the same request.
type ClearBounce struct{ Email string }
type Cleared struct{ Cleared bool }

// ChangeEmail is fold change-email's request: the address the account has
// and the new one.
type ChangeEmail struct{ Old, New string }

// Call sends one command to the running server, with in as its JSON body
// when it is not nil. ok is false when no server is listening.
func Call(dataDir, method, path string, in, out any) (bool, error) {
	client := &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socketPath(dataDir))
		}}}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return false, err
		}
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, "http://server"+path, body)
	resp, err := client.Do(req)
	if err != nil {
		var ne *net.OpError
		if errors.As(err, &ne) || errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		json.NewDecoder(resp.Body).Decode(&e)
		return true, errors.New(e.Error)
	}
	return true, json.NewDecoder(resp.Body).Decode(out)
}

// Reseal re-encrypts every sealed setting and second-factor secret with the
// current secret after a rotation (SECRET_KEY_PREVIOUS set).
type Reseal struct{}

func (Reseal) Action() string { return "keys.reseal" }

func (Reseal) Apply(tx *write.Tx) error {
	n, err := settings.Reseal(tx)
	if err != nil {
		return err
	}
	m, err := accounts.ResealSecondFactors(tx)
	if err != nil {
		return err
	}
	if n += m; n == 0 {
		return write.ErrNothing
	}
	tx.Detail("count", fmt.Sprint(n))
	return nil
}
