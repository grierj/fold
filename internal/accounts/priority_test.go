package accounts_test

import (
	"testing"

	"fold/internal/accounts"
	"fold/internal/notices"
	"fold/internal/write"
)

func TestAccountMailJobsHaveAuthPriority(t *testing.T) {
	authJobs := []string{
		accounts.JobLinkMail,
		accounts.JobApprovedMail,
		accounts.JobWelcomeMail,
		accounts.JobInvitationMail,
		accounts.JobAccountExists,
		accounts.JobRequestReceived,
		accounts.JobTeenRequest,
		accounts.JobGuestConfirm,
		accounts.JobGuestGoing,
		accounts.JobEmailCurrent,
		accounts.JobEmailNew,
		accounts.JobEmailChanged,
		accounts.JobEmailChangedFeedOff,
		accounts.JobEmailTaken,
		accounts.JobErasedMail,
		notices.JobAuditMail,
	}
	for _, kind := range authJobs {
		if got := write.DefaultPriority(kind); got != write.PriorityAuth {
			t.Errorf("DefaultPriority(%q) = %d, want PriorityAuth (%d)", kind, got, write.PriorityAuth)
		}
	}
}
