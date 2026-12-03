package notify

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// SubscribeRequest asks for notifications at a URL.
type SubscribeRequest struct {
	URL      string
	Label    string
	ReturnTo string // where the dashboard goes once subscribed
}

// FieldError is one invalid field.
type FieldError struct {
	Field, Message string
}

// ValidationError lists a request's invalid fields.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	msgs := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		msgs[i] = f.Field + ": " + f.Message
	}
	return "notify: invalid subscription: " + strings.Join(msgs, "; ")
}

func (e *ValidationError) add(field, msg string) *ValidationError {
	if e == nil {
		e = &ValidationError{}
	}
	e.Fields = append(e.Fields, FieldError{Field: field, Message: msg})
	return e
}

// err returns e as an error, or a nil error if e has no fields. A nil
// *ValidationError must not be returned as an error: it would not be nil.
func (e *ValidationError) err() error {
	if e == nil || len(e.Fields) == 0 {
		return nil
	}
	return e
}

// MaxLabel is the most characters a subscription label may have.
const MaxLabel = 40

// Validate checks the request, normalizing its label.
func (r *SubscribeRequest) Validate() error {
	var errs *ValidationError
	u, err := url.Parse(r.URL)
	switch {
	case err != nil || u.Host == "":
		errs = errs.add("url", "must be an absolute URL")
	case u.Scheme != "https":
		errs = errs.add("url", "must use https")
	}
	r.Label = truncate(strings.TrimSpace(r.Label), MaxLabel)
	if r.ReturnTo != "" && !localPath(r.ReturnTo) {
		errs = errs.add("returnTo", "must be a path on this site")
	}
	return errs.err()
}

// truncate shortens s to at most n runes.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// localPath reports whether p is a path on this site that a browser cannot
// read as another host: it starts with one slash, has no backslash (which
// browsers treat as a slash) and no control characters, and parses to a
// path with no scheme or host.
func localPath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return false
	}
	if strings.ContainsAny(p, "\\") || strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	u, err := url.Parse(p)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}
