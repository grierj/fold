package app

import (
	"errors"
	"net/http"

	"fold/internal/accounts"
	"fold/internal/people"
	"fold/internal/write"
)

type teenRequestForm struct {
	Action                   string
	BirthDate, GuardianEmail Field
	Errors                   []FieldError
}

func newTeenRequestForm(token, birthDate, guardianEmail, dateError, emailError string) teenRequestForm {
	birth := Field{ID: "birth-date", Name: "birth_date", Label: "Your birth date", Type: "date", Autocomplete: "bday", Value: birthDate, Required: true, Error: dateError}
	guardian := Field{ID: "guardian-email", Name: "guardian_email", Label: "Your parent or guardian's email", Type: "email", Value: guardianEmail, MaxLength: maxEmail,
		Hint: "Use the email they sign in with here. If they need an account, ask them to request one first.", Required: true, Error: emailError}
	focusFirstError(&birth, &guardian)
	return teenRequestForm{"/l/" + token, birth, guardian, errorSummary(birth, guardian)}
}

func (a *App) postTeenRequest(w http.ResponseWriter, r *http.Request, token string) {
	birthDate, validDate := text(r, "birth_date", 10)
	if !validDate {
		birthDate = ""
	}
	guardianEmail, validEmail := text(r, "guardian_email", maxEmail)
	if !validEmail {
		guardianEmail = ""
	}
	c := &accounts.FinishTeenRequest{Token: token, BirthDate: birthDate, GuardianEmail: people.NormalizeEmail(guardianEmail)}
	err := a.exec.Run(r.Context(), write.Anonymous(), c)
	var dateError, emailError string
	switch {
	case errors.Is(err, write.ErrNotAllowed):
		a.showLink(w, r, false)
		return
	case errors.Is(err, accounts.ErrTeenBirthDate):
		dateError = "Enter a birth date for someone aged 13 to 17."
	case errors.Is(err, accounts.ErrTeenGuardianEmail):
		emailError = "Enter an email address like name@example.org."
	case errors.Is(err, accounts.ErrTeenSameInbox):
		emailError = "Use a different email address from your own."
	case err != nil:
		a.serverError(w, r, err)
		return
	case c.Under13:
		a.renderPlain(w, r, http.StatusOK, "request_under13", nil)
		return
	default:
		a.renderPlain(w, r, http.StatusOK, "request_teen_sent", nil)
		return
	}
	a.renderPlain(w, r, http.StatusUnprocessableEntity, "request_teen", newTeenRequestForm(token, birthDate, guardianEmail, dateError, emailError))
}
