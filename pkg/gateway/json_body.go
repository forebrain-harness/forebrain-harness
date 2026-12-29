package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// The wire budgets a request body is read with. Every configuration handler in
// this package reads its body through decodeJSONBody with one of them, so a
// body past the budget is refused as too large instead of being read as a
// malformed document.
const (
	// jsonBodyLimitSmall bounds a body that only names things: an id, a path, a
	// flag, a switch.
	jsonBodyLimitSmall = 1 << 16
	// jsonBodyLimitDefault bounds a body that carries something a person typed
	// or pasted: a message, a skill file, a config section.
	jsonBodyLimitDefault = 1 << 20
)

// The two body-level refusals decodeJSONBody answers with. A handler maps them
// the same way everywhere: too large is 413 request body too large, a second
// document is 400 trailing JSON content, and everything else is the handler's
// own sentence for a body it could not read.
var (
	errJSONBodyTooLarge = errors.New("request body too large")
	errJSONTrailing     = errors.New("trailing JSON content")
)

// jsonBodyOption tailors one decodeJSONBody call.
type jsonBodyOption func(*jsonBodyDecode)

// jsonBodyDecode is the settled shape of one body read.
type jsonBodyDecode struct {
	strict     bool
	allowEmpty bool
}

// jsonBodyStrict refuses a field the target does not name.
func jsonBodyStrict() jsonBodyOption {
	return func(o *jsonBodyDecode) { o.strict = true }
}

// jsonBodyAllowEmpty reads an empty body as no body at all: the first Decode's
// io.EOF is not a failure and the target stays as the caller declared it.
func jsonBodyAllowEmpty() jsonBodyOption {
	return func(o *jsonBodyDecode) { o.allowEmpty = true }
}

// decodeJSONBody reads exactly one JSON document from r.Body into dst.
//
// The body is read through http.MaxBytesReader, so a body past limit is refused
// as errJSONBodyTooLarge rather than cut in half and reported as a malformed
// document. A second document — or any byte after the first — is refused as
// errJSONTrailing instead of being silently dropped: one request carries one
// document, and a request that carried two leaves the caller unable to tell
// which one took effect. Anything else is the decoder's own error, handed back
// unchanged so the handler keeps the sentence it already answers with.
//
// w is the ResponseWriter the read budget is handed to. http.MaxBytesReader
// uses it only to tell the server to close the connection after an oversized
// body, so a caller with no writer of its own — a decoder helper whose callers
// answer in their own shape — may pass nil; the refusal and its classification
// are the same either way.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, limit int64, dst any, opts ...jsonBodyOption) error {
	var cfg jsonBodyDecode
	for _, opt := range opts {
		opt(&cfg)
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if cfg.strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(dst); err != nil {
		if isJSONBodyTooLarge(err) {
			return errJSONBodyTooLarge
		}
		if cfg.allowEmpty && errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if isJSONBodyTooLarge(err) {
			return errJSONBodyTooLarge
		}
		return errJSONTrailing
	}
	return nil
}

// isJSONBodyTooLarge reports whether the read budget, not the document, is what
// stopped the decode.
func isJSONBodyTooLarge(err error) bool {
	var tooLarge *http.MaxBytesError
	return errors.As(err, &tooLarge)
}

// jsonBodyStatus is how a failed body read reads on the wire: a body past its
// budget is 413, a second document is 400 trailing JSON content, and any other
// parse failure is 400 with fallback — or with the decoder's own sentence when
// the handler has no wording of its own. classified says the failure was one of
// the two body-level refusals, so a handler that answers in its own shape can
// render them verbatim instead of rewording them.
func jsonBodyStatus(err error, fallback string) (status int, message string, classified bool) {
	switch {
	case errors.Is(err, errJSONBodyTooLarge):
		return http.StatusRequestEntityTooLarge, errJSONBodyTooLarge.Error(), true
	case errors.Is(err, errJSONTrailing):
		return http.StatusBadRequest, errJSONTrailing.Error(), true
	}
	if fallback == "" {
		return http.StatusBadRequest, err.Error(), false
	}
	return http.StatusBadRequest, fallback, false
}

// writeJSONBodyError answers a failed decodeJSONBody in the plain-text shape
// the configuration handlers answer in: pass the sentence the handler already
// replies with for a body it could not read, or "" where that sentence is the
// decoder's own.
func writeJSONBodyError(w http.ResponseWriter, err error, fallback string) {
	status, message, _ := jsonBodyStatus(err, fallback)
	http.Error(w, message, status)
}
