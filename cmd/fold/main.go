// Command fold is the whole application: the web server and the few commands
// an operator runs on the server.
//
//	fold serve              run the site (the container's default)
//	fold backup             take a backup now
//	fold backups            list backups
//	fold restore NAME       restore a backup (ends every session)
//	fold discard-restore-copies
//	                        delete offline recovery copies after a legacy rollback
//	fold setup-code         print the setup code while setup is unfinished
//	fold clear-bounce EMAIL let the site email an address again after a
//	                        bounce or a spam complaint (R69)
//	fold change-email OLD NEW
//	                        start a change of email for someone whose old
//	                        inbox is gone, admins included (R86)
//	fold reset-second-factor EMAIL
//	                        reset an admin's authenticator app when no other
//	                        admin can (R84)
//	fold make-admin EMAIL   make an active member an admin when none is left
//	fold verify             check the audit log's chain
//	fold healthcheck        exit 0 if the site answers (for Docker)
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // every IANA zone, whatever the image carries

	"fold/internal/audit"
	"fold/internal/backup"
	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/mail"
	"fold/internal/server"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if err := run(cmd, os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "fold:", err)
		os.Exit(1)
	}
}

func run(cmd string, args []string) error {
	switch cmd {
	case "serve":
		env, err := server.ReadEnv(os.Getenv)
		if err != nil {
			return err
		}
		log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return server.Serve(ctx, env, log)
	case "healthcheck":
		addr := os.Getenv("LISTEN")
		if addr == "" || addr[0] == ':' {
			addr = "127.0.0.1" + addr
			if addr == "127.0.0.1" {
				addr = "127.0.0.1:8080"
			}
		}
		c := &http.Client{Timeout: 3 * time.Second}
		resp, err := c.Get("http://" + addr + "/healthz")
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("health: %s", resp.Status)
		}
		return nil
	case "backup":
		var m backup.Meta
		if err := callServer("POST", "/backup", &m); err != nil {
			return err
		}
		fmt.Printf("Backup %s taken (audit checkpoint %s).\n", m.Name, m.Checkpoint)
		return nil
	case "backups":
		list, err := backup.List(dataDir())
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("No backups yet. One is taken every night at 3 am, church time.")
		}
		for _, m := range list {
			fmt.Println(backupLine(m))
		}
		return nil
	case "restore":
		return restore(args)
	case "discard-restore-copies":
		if len(args) != 0 {
			return errors.New("fold discard-restore-copies takes no arguments")
		}
		if err := verify(); err != nil {
			return err
		}
		if err := backup.DiscardRestoreCopies(dataDir()); err != nil {
			return err
		}
		fmt.Println("Removed any saved copies from offline restores.")
		return nil
	case "setup-code":
		var code string
		if err := callServer("GET", "/setup-code", &code); err != nil {
			return err
		}
		if code == "" {
			fmt.Println("Setup is finished; there is no setup code.")
			return nil
		}
		fmt.Println(code)
		return nil
	case "clear-bounce":
		return clearBounce(args)
	case "change-email":
		return changeEmail(args)
	case "reset-second-factor":
		return resetSecondFactor(args)
	case "make-admin":
		return makeAdmin(args)
	case "verify":
		return verify()
	}
	return fmt.Errorf("unknown command %q (try serve, backup, backups, restore, discard-restore-copies, setup-code, clear-bounce, change-email, reset-second-factor, make-admin, verify)", cmd)
}

func dataDir() string {
	if d := os.Getenv("DATA_DIR"); d != "" {
		return d
	}
	return "/data"
}

func callServer(method, path string, out any) error {
	return callServerWith(method, path, nil, out)
}

func callServerWith(method, path string, in, out any) error {
	ok, err := server.Call(dataDir(), method, path, in, out)
	if !ok && err == nil {
		return errors.New("the server is not running; start it first (docker compose up -d)")
	}
	return err
}

// restore asks the running server to restore. When the server is stopped
// (perhaps because the database will not open), it restores directly.
func restore(args []string) error {
	if len(args) != 1 || !backup.ValidName(args[0]) {
		return errors.New("name the backup to restore, for example: fold restore 20261125-100000 (fold backups lists them)")
	}
	var m backup.Meta
	ok, err := server.Call(dataDir(), "POST", "/restore?name="+args[0], nil, &m)
	if !ok && err == nil {
		env, err := server.ReadEnv(os.Getenv)
		if err != nil {
			return err
		}
		l, err := server.Lock(env.DataDir)
		if err != nil {
			return fmt.Errorf("the server seems to be running but not answering: %w", err)
		}
		defer l.Close()
		m, err = backup.RestoreOffline(context.Background(), env.DataDir, server.DBPath(env.DataDir), args[0], clock.Real{}, env.Keys)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	fmt.Print(restoredMessage(m))
	return nil
}

// clearBounce asks the running server to clear the stops on one address
// (R69). It never prints the address: the terminal's output may be kept.
func clearBounce(args []string) error {
	if len(args) != 1 || !mail.ValidAddress(strings.ToLower(strings.TrimSpace(args[0]))) {
		return errors.New("name the email address, for example: fold clear-bounce pat@example.org")
	}
	var c server.Cleared
	if err := callServerWith("POST", "/clear-bounce", server.ClearBounce{Email: strings.ToLower(strings.TrimSpace(args[0]))}, &c); err != nil {
		return err
	}
	fmt.Print(clearedMessage(c.Cleared))
	return nil
}

// changeEmail asks the running server to start a change of email (R86):
// a link goes to the new address, and the person opens it there. Like
// clearBounce it never prints an address, and it says the same whether or
// not an account has the old one.
func changeEmail(args []string) error {
	var from, to string
	if len(args) == 2 {
		from, to = strings.ToLower(strings.TrimSpace(args[0])), strings.ToLower(strings.TrimSpace(args[1]))
	}
	if !mail.ValidAddress(from) || !mail.ValidAddress(to) || from == to {
		return errors.New("name the address they have and the new one, for example: fold change-email pat@old.example pat@new.example")
	}
	if err := callServerWith("POST", "/change-email", server.ChangeEmail{Old: from, New: to}, &struct{}{}); err != nil {
		return err
	}
	fmt.Print(changeEmailMessage)
	return nil
}

// resetSecondFactor asks the running server to reset an admin's
// authenticator app (R84). Like changeEmail it never prints the address, and it says
// the same whether or not anyone has one under it.
func resetSecondFactor(args []string) error {
	var addr string
	if len(args) == 1 {
		addr = strings.ToLower(strings.TrimSpace(args[0]))
	}
	if !mail.ValidAddress(addr) {
		return errors.New("name the administrator's email address, for example: fold reset-second-factor pat@example.org")
	}
	if err := callServerWith("POST", "/reset-second-factor", server.ClearBounce{Email: addr}, &struct{}{}); err != nil {
		return err
	}
	fmt.Print(resetSecondFactorMessage)
	return nil
}

// makeAdmin asks the running server to make an active member an admin,
// for a church left with none. Like resetSecondFactor it never prints the
// address, and says the same whether or not anyone active has it.
func makeAdmin(args []string) error {
	var addr string
	if len(args) == 1 {
		addr = strings.ToLower(strings.TrimSpace(args[0]))
	}
	if !mail.ValidAddress(addr) {
		return errors.New("name the member's email address, for example: fold make-admin pat@example.org")
	}
	if err := callServerWith("POST", "/make-admin", server.ClearBounce{Email: addr}, &struct{}{}); err != nil {
		return err
	}
	fmt.Print(makeAdminMessage)
	return nil
}

const makeAdminMessage = "If an active member has that address, they're an administrator now: they were signed out everywhere, and they set up their\n" +
	"authenticator app after signing in again. Every administrator has been told.\n"

const resetSecondFactorMessage = "If that address has an authenticator app set up, it was reset: its codes and recovery codes no longer work,\n" +
	"they were signed out everywhere, and they and every administrator have been told. They set it up again the next time they open an admin page.\n"

const changeEmailMessage = "If an active account has the first address, a link to confirm the new one is on its way there, and every administrator has been told.\n" +
	"Nothing changes until the person opens it. It works once, within 24 hours; then they sign in with the new address.\n"

func clearedMessage(cleared bool) string {
	if cleared {
		return "Cleared. The site emails that address again, sign-in links included.\n" +
			"If Postmark also stopped sending to it, reactivate it there too (under the stream, Suppressions).\n"
	}
	return "Nothing to clear: the site isn't holding back email to that address.\n" +
		"If they still get nothing, check it is the address on their account, and Postmark's Suppressions.\n"
}

// backupLine is one backup in fold backups. Its name is the time it was
// taken in UTC, so the time beside it is too, and says so.
func backupLine(m backup.Meta) string {
	return strings.TrimSpace(fmt.Sprintf("%s  taken %s  audit row %d  %s", m.Name, m.TakenAt.UTC().Format("Mon 2 Jan 2006 15:04 UTC"), m.Checkpoint.Seq, m.Note))
}

// restoredMessage is what a restore says it did, and what it lost (R65).
func restoredMessage(m backup.Meta) string {
	return fmt.Sprintf("Restored backup %s. Everyone was signed out and every emailed link stopped working, but the unsubscribe links in email already sent, which can only turn email off.\n"+
		"Email choices made since this backup are lost; people may need to turn them off again.\n"+
		"Anyone deleted since this backup was taken was erased again.\n"+
		"Audit checkpoint of the backup: %s\n", m.Name, m.Checkpoint)
}

// verify checks the chain of the live database, read-only.
func verify() error {
	r, err := db.OpenReader(server.DBPath(dataDir()))
	if err != nil {
		return err
	}
	defer r.Close()
	var rep audit.Report
	err = r.Read(context.Background(), func(q *sql.Tx) error {
		var err error
		rep, err = audit.Verify(context.Background(), q)
		return err
	})
	if err != nil {
		return err
	}
	if !rep.Intact() {
		return fmt.Errorf("the audit log is broken: %s", rep.Problem)
	}
	fmt.Printf("The audit log is whole: %d rows, checkpoint %s\n", rep.Rows, rep.Last)
	return nil
}
