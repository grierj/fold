package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"fold/internal/announce"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// Separate envelopes keep addresses and unsubscribe tokens private. The
// mail service must accept the guardian's copy before the teen's is sent.
func (m *Mailer) sendMemberMessage(ctx context.Context, j write.Job) error {
	var msg announce.MemberMail
	if err := json.Unmarshal(j.Secret, &msg); err != nil {
		return write.Permanent(errors.New("member message is missing"))
	}
	for {
		var d announce.Delivery
		var s settings.Settings
		token := msg.Token
		err := m.Reader.Read(ctx, func(q *sql.Tx) error {
			var err error
			if d, err = announce.NextMemberCopy(ctx, q, j.Ref); err != nil {
				return err
			}
			if d.Guardian {
				token = msg.GuardianToken
			}
			sw, on, err := notices.OptionalFor(ctx, q, token, policy.Broadcast)
			if err != nil {
				return err
			}
			if !on || sw != policy.LeaderMessages {
				return announce.ErrUnavailable
			}
			s, err = settings.Load(ctx, q)
			return err
		})
		// Keep the guardian's link if their copy has already gone, even if
		// the teen's copy fails or consent changes between deliveries.
		discard := func() error {
			err := m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: msg.Token})
			if d.Guardian {
				err = errors.Join(err, m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: msg.GuardianToken}))
			}
			return err
		}
		if errors.Is(err, announce.ErrUnavailable) {
			return discard()
		}
		if err != nil {
			return err
		}
		e := announcement(s, d.Author, msg.Subject, msg.Body)
		e.Optional = m.optionalFoot(s, policy.LeaderMessages, token)
		line := "A message for you from " + d.Group + "."
		if d.Guardian {
			line = "Your copy of a message for " + d.Member + "."
		} else if d.Teen {
			line += " Your guardian was sent a copy."
		}
		e.Before = []string{line}
		sent, err := m.send(ctx, s, d.Address, e)
		if !sent && (err == nil || write.IsPermanent(err) || j.Last()) {
			return errors.Join(err, discard())
		}
		if err != nil {
			return err
		}
		if !d.Guardian {
			return nil
		}
		if err := m.Exec.Run(ctx, write.System(), announce.GuardianCopied{ID: j.Ref}); err != nil {
			return err
		}
	}
}
