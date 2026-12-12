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
	"syscall"
	"time"

	"fold/internal/accounts"
	"fold/internal/app"
	"fold/internal/backup"
	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/settings"
	"fold/internal/write"
)

// The owner-only Unix socket keeps operator commands inside the single writer.
// Unix sockaddr_un.sun_path is limited to ~104-108 bytes across platforms.
const maxSocketPath = 100

func socketPath(dataDir string) string { return filepath.Join(dataDir, "control.sock") }

type control struct {
	maintenance *maintenance
	env         Env
	exec        *write.Executor
	reader      *db.Reader
	app         *app.App
	log         *slog.Logger
	unlock      func(personUID string) // lifts an account's code lock, in the server's memory
}

func (c *control) listen() (net.Listener, error) {
	p := socketPath(c.env.DataDir)
	if len(p) >= maxSocketPath {
		return nil, fmt.Errorf("control socket path %q is too long (%d bytes; Unix limit is %d); set a shorter DATA_DIR", p, len(p), maxSocketPath)
	}
	// The server lock prevents removing another running server’s socket.
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove stale control socket: %w", err)
	}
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
	mux.HandleFunc("GET /setup-code", func(w http.ResponseWriter, r *http.Request) {
		code, err := c.setupCode(r.Context())
		reply(w, code, err)
	})
	mux.HandleFunc("POST /clear-bounce", func(w http.ResponseWriter, r *http.Request) {
		var in EmailAddress
		if !readRequest(w, r, &in) {
			return
		}
		cmd := &notices.ClearAddress{Address: in.Email}
		err := c.exec.Run(r.Context(), write.System(), cmd)
		reply(w, Cleared{Cleared: cmd.Cleared}, err)
	})
	mux.HandleFunc("POST /change-email", func(w http.ResponseWriter, r *http.Request) {
		var in ChangeEmail
		if !readRequest(w, r, &in) {
			return
		}
		err := c.exec.Run(r.Context(), write.System(), accounts.ServerEmailChange{Old: in.Old, New: in.New})
		reply(w, struct{}{}, err)
	})
	mux.HandleFunc("POST /reset-second-factor", func(w http.ResponseWriter, r *http.Request) {
		var in EmailAddress
		if !readRequest(w, r, &in) {
			return
		}
		cmd := &accounts.ServerResetSecondFactor{Email: in.Email}
		err := c.exec.Run(r.Context(), write.System(), cmd)
		if err == nil && cmd.UID != "" {
			c.unlock(cmd.UID)
		}
		reply(w, struct{}{}, err)
	})
	mux.HandleFunc("POST /make-admin", func(w http.ResponseWriter, r *http.Request) {
		var in EmailAddress
		if !readRequest(w, r, &in) {
			return
		}
		reply(w, struct{}{}, c.exec.Run(r.Context(), write.System(), accounts.ServerMakeAdmin{Email: in.Email}))
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.maintenance != nil {
			if r.Method == http.MethodPost && r.URL.Path == "/restore" {
				name := r.URL.Query().Get("name")
				if !backup.ValidName(name) {
					reply(w, nil, errors.New("invalid backup name"))
					return
				}
				if result := c.maintenance.start(name, nil); result != nil {
					out := <-result
					reply(w, out.meta, out.err)
					return
				}
			} else if release := c.maintenance.Enter(); release != nil {
				defer release()
				mux.ServeHTTP(w, r)
				return
			}
			reply(w, nil, errors.New("maintenance is in progress. Try again in a moment"))
			return
		}
		mux.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second}
	srv.Serve(ln)
}

// Addresses travel in the request body so paths and logs never contain them.
func readRequest(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(in); err != nil {
		reply(w, nil, errors.New("the request could not be read"))
		return false
	}
	return true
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

type EmailAddress struct{ Email string }
type Cleared struct{ Cleared bool }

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
	req, err := http.NewRequest(method, "http://server"+path, body)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		var ne *net.OpError
		if errors.As(err, &ne) && ne.Op == "dial" && (errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)) {
			return false, nil
		}
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
			return true, fmt.Errorf("control server returned %s: %w", resp.Status, err)
		}
		if e.Error == "" {
			return true, fmt.Errorf("control server returned %s", resp.Status)
		}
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
