package gateway

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// jsonBodyRequest builds a request that carries raw as its body, the way a
// client that mis-encoded its JSON would send it.
func jsonBodyRequest(raw string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/probe", strings.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// jsonBodyTarget is the shape a configuration handler decodes into.
type jsonBodyTarget struct {
	Name   string `json:"name"`
	Pinned bool   `json:"pinned"`
}

func TestDecodeJSONBodyReadsOneDocument(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":"alpha","pinned":true}`), jsonBodyLimitSmall, &in)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if in.Name != "alpha" || !in.Pinned {
		t.Fatalf("decoded %+v, want name alpha and pinned", in)
	}
}

func TestDecodeJSONBodyRefusesTrailingDocument(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":"alpha"}{"name":"beta"}`), jsonBodyLimitSmall, &in)
	if !errors.Is(err, errJSONTrailing) {
		t.Fatalf("err = %v, want %v", err, errJSONTrailing)
	}
}

func TestDecodeJSONBodyRefusesOversizeBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	raw := `{"name":"` + strings.Repeat("a", 1<<12) + `"}`
	err := decodeJSONBody(rec, jsonBodyRequest(raw), 1024, &in)
	if !errors.Is(err, errJSONBodyTooLarge) {
		t.Fatalf("err = %v, want %v", err, errJSONBodyTooLarge)
	}
}

func TestDecodeJSONBodyRefusesOversizeTrailingBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	raw := `{"name":"alpha"}` + strings.Repeat(" ", 1<<12)
	err := decodeJSONBody(rec, jsonBodyRequest(raw), 1<<8, &in)
	if !errors.Is(err, errJSONBodyTooLarge) {
		t.Fatalf("err = %v, want %v", err, errJSONBodyTooLarge)
	}
	if in.Name != "alpha" {
		t.Fatalf("the first document did not decode: %+v", in)
	}
}

func TestDecodeJSONBodyReportsMalformedBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":`), jsonBodyLimitSmall, &in)
	if err == nil {
		t.Fatal("a truncated document decoded")
	}
	if errors.Is(err, errJSONTrailing) || errors.Is(err, errJSONBodyTooLarge) {
		t.Fatalf("a malformed body was classified as a body-level refusal: %v", err)
	}
}

func TestDecodeJSONBodyEmptyBody(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(""), jsonBodyLimitSmall, &in)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
	rec = httptest.NewRecorder()
	in = jsonBodyTarget{}
	err = decodeJSONBody(rec, jsonBodyRequest("   "), jsonBodyLimitSmall, &in, jsonBodyAllowEmpty())
	if err != nil {
		t.Fatalf("an empty body was refused under jsonBodyAllowEmpty: %v", err)
	}
	if in.Name != "" || in.Pinned {
		t.Fatalf("an empty body changed the target: %+v", in)
	}
}

func TestDecodeJSONBodyStrictRefusesUnknownField(t *testing.T) {
	var in jsonBodyTarget
	rec := httptest.NewRecorder()
	err := decodeJSONBody(rec, jsonBodyRequest(`{"name":"alpha","surprise":1}`), jsonBodyLimitSmall, &in, jsonBodyStrict())
	if err == nil {
		t.Fatal("an unknown field decoded under jsonBodyStrict")
	}
	if !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("err = %v, want an unknown field refusal", err)
	}
}

func TestJSONBodyStatusClassifies(t *testing.T) {
	status, message, classified := jsonBodyStatus(errJSONBodyTooLarge, "json")
	if status != http.StatusRequestEntityTooLarge || message != "request body too large" || !classified {
		t.Fatalf("too large: %d %q %v", status, message, classified)
	}
	status, message, classified = jsonBodyStatus(errJSONTrailing, "json")
	if status != http.StatusBadRequest || message != "trailing JSON content" || !classified {
		t.Fatalf("trailing: %d %q %v", status, message, classified)
	}
	parse := errors.New("invalid character 'x'")
	status, message, classified = jsonBodyStatus(parse, "json")
	if status != http.StatusBadRequest || message != "json" || classified {
		t.Fatalf("plain with fallback: %d %q %v", status, message, classified)
	}
	status, message, classified = jsonBodyStatus(parse, "")
	if status != http.StatusBadRequest || message != parse.Error() || classified {
		t.Fatalf("plain without fallback: %d %q %v", status, message, classified)
	}
}

func TestWriteJSONBodyErrorAnswersTheClassification(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSONBodyError(rec, errJSONBodyTooLarge, "json")
	if rec.Code != http.StatusRequestEntityTooLarge || strings.TrimSpace(rec.Body.String()) != "request body too large" {
		t.Fatalf("too large: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeJSONBodyError(rec, errJSONTrailing, "json")
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "trailing JSON content" {
		t.Fatalf("trailing: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeJSONBodyError(rec, errors.New("invalid character 'x'"), "json")
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "json" {
		t.Fatalf("fallback: %d %q", rec.Code, rec.Body.String())
	}
}

// TestHandleInternalRunOpWordsItsOwnBodyFailure: the forwarded run-op endpoint
// keeps its own sentence for a body it could not read, and takes the shared
// refusals verbatim — too large is 413, a second document is 400 trailing JSON
// content.
func TestHandleInternalRunOpWordsItsOwnBodyFailure(t *testing.T) {
	s := &Server{}
	rec := httptest.NewRecorder()
	s.handleInternalRunOp(rec, jsonBodyRequest(`{"op":"`+strings.Repeat("a", 2<<20)+`"}`))
	if rec.Code != http.StatusRequestEntityTooLarge || strings.TrimSpace(rec.Body.String()) != "request body too large" {
		t.Fatalf("oversize: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.handleInternalRunOp(rec, jsonBodyRequest(`{"op":"input"}{"op":"stop"}`))
	if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != "trailing JSON content" {
		t.Fatalf("trailing: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.handleInternalRunOp(rec, jsonBodyRequest(`{"op":`))
	if rec.Code != http.StatusBadRequest || !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "internal run-op body: ") {
		t.Fatalf("malformed: %d %q", rec.Code, rec.Body.String())
	}
}
