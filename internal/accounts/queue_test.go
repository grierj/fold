package accounts_test

import (
	"context"
	"testing"

	"fold/internal/accounts"
	"fold/internal/testenv"
	"fold/internal/write"
)

type holdWriter struct {
	started chan struct{}
	release chan struct{}
}

func (holdWriter) Action() string { return "test.hold" }
func (h holdWriter) Apply(tx *write.Tx) error {
	close(h.started)
	select {
	case <-tx.Context().Done():
		return tx.Context().Err()
	case <-h.release:
		return nil
	}
}

func TestShutdownFinishesAcceptedRequests(t *testing.T) {
	env := testenv.New(t)
	if _, err := env.Writer.Exec("INSERT INTO people(uid,name,email,status,created_at,updated_at) VALUES ('m','Member','member@example.org','active',0,0)"); err != nil {
		t.Fatal(err)
	}
	q := accounts.NewQueue(env.Exec, env.Log)
	hold := holdWriter{make(chan struct{}), make(chan struct{})}
	q.Add(hold)
	q.Add(accounts.RequestSignIn{Email: "member@example.org"})
	stop := make(chan struct{})
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		defer close(done)
		q.Run(ctx, stop)
	}()
	<-hold.started
	close(stop)
	close(hold.release)
	<-done
	if env.Count(t, "SELECT count(*) FROM audit_log WHERE action='test.hold'") != 1 ||
		env.Count(t, "SELECT count(*) FROM jobs WHERE kind='mail.link'") != 1 {
		t.Fatal("shutdown dropped running or queued work")
	}
}
