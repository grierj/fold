package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/settings"
	"fold/internal/write"
)

// LiftBroadcastStop lifts Postmark's stop on the broadcast stream for the
// address a person turned announcements and reminders back on for
// (notices.JobBroadcastOn, R103). It talks only to the mail service setup
// named (R22); with any other there is nothing to lift. When Postmark
// refuses, or its last try fails, the site's stop goes back on and the
// person is told at the bell.
func (m *Mailer) LiftBroadcastStop(ctx context.Context, j write.Job) error {
	var on notices.BroadcastOn
	if json.Unmarshal(j.Secret, &on) != nil || on.Address == "" {
		return write.Permanent(errors.New("the address is gone"))
	}
	var s settings.Settings
	if err := m.Reader.Read(ctx, func(q *sql.Tx) (err error) {
		s, err = settings.Load(ctx, q)
		return err
	}); err != nil {
		return err
	}
	if s[settings.MailProvider] != "postmark" {
		return nil
	}
	token, err := s.Open(m.Keys, settings.PostmarkToken)
	if err != nil {
		err = write.Permanent(fmt.Errorf("the saved Postmark token could not be read with this server's secret key: %w", err))
	} else {
		p := mail.NewPostmark(token, s[settings.MailFrom], s[settings.PostmarkBroadcast])
		if m.PostmarkAPI != "" {
			p.API = m.PostmarkAPI
		}
		err = p.Unsuppress(ctx, on.Address)
	}
	switch {
	case err == nil:
		return nil
	case !write.IsPermanent(err) && !mail.IsPermanent(err) && !j.Last():
		return err
	}
	// Safe to run twice: the stop already back changes nothing.
	if err := m.Exec.Run(ctx, write.System(), notices.BroadcastStillOff{PersonID: j.Ref, BroadcastOn: on}); err != nil {
		return err
	}
	return write.Permanent(err)
}
