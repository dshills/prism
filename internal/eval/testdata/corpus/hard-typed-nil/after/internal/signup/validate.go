package signup

import (
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	minPasswordRunes = 10
	maxPasswordBytes = 72 // bcrypt ignores anything past 72 bytes
	maxNameRunes     = 80
	minAge           = 13
)

// FieldError is one invalid field of a request.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ValidationError lists every invalid field of a request, so that a form
// can show them all at once instead of one per submission.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Message
	}
	return "signup: invalid request: " + strings.Join(parts, "; ")
}

// add records an invalid field. It may be called on a nil
// *ValidationError, which it allocates, so a validator need not create one
// until a field fails.
func (e *ValidationError) add(field, code, msg string) *ValidationError {
	if e == nil {
		e = &ValidationError{}
	}
	e.Fields = append(e.Fields, FieldError{Field: field, Code: code, Message: msg})
	return e
}

// Normalize trims the request's fields and lower-cases its email, as
// Validate and the account store expect.
func (r *Request) Normalize() {
	r.Email = strings.ToLower(strings.TrimSpace(r.Email))
	r.Name = strings.Join(strings.Fields(r.Name), " ")
}

// Validate checks every field of a normalized request and reports all the
// invalid ones in a *ValidationError.
func (r *Request) Validate(now time.Time) error {
	var errs *ValidationError

	switch addr, err := mail.ParseAddress(r.Email); {
	case r.Email == "":
		errs = errs.add("email", "required", "Enter your email address.")
	case err != nil || addr.Address != r.Email || addr.Name != "":
		errs = errs.add("email", "invalid", "Enter an email address like name@example.com.")
	}

	switch {
	case utf8.RuneCountInString(r.Password) < minPasswordRunes:
		errs = errs.add("password", "too_short", "Use at least 10 characters.")
	case len(r.Password) > maxPasswordBytes:
		errs = errs.add("password", "too_long", "Use at most 72 bytes.")
	case strings.EqualFold(r.Password, r.Email):
		errs = errs.add("password", "is_email", "Don't use your email address as your password.")
	}

	switch {
	case r.Name == "":
		errs = errs.add("name", "required", "Enter your name.")
	case utf8.RuneCountInString(r.Name) > maxNameRunes:
		errs = errs.add("name", "too_long", "Use at most 80 characters.")
	case strings.IndexFunc(r.Name, unicode.IsControl) >= 0:
		errs = errs.add("name", "invalid", "Remove control characters from your name.")
	}

	if r.BirthDate != "" {
		born, err := time.Parse(time.DateOnly, r.BirthDate)
		switch {
		case err != nil:
			errs = errs.add("birthDate", "invalid", "Enter a date as YYYY-MM-DD.")
		case born.AddDate(minAge, 0, 0).After(now):
			errs = errs.add("birthDate", "too_young", "You must be at least 13 to sign up.")
		}
	}

	return errs
}
