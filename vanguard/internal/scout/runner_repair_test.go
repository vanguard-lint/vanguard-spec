package scout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// repairMock returns an invalid answer on the first provider call and the
// same `good` answer afterwards, capturing every request body it received.
func repairMock(t *testing.T, bodies *[]string, bad, good string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		*bodies = append(*bodies, string(b))
		content := bad
		if len(*bodies) > 1 {
			content = good
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": content}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A validation failure must tell the model what was wrong on the retry:
// resending the identical prompt reproduces the identical malformation,
// and the observed behavior (implementer "no balanced JSON", completeness
// trailing bracket) was exactly that — three identical tries, seat dead.
func TestRepairContextCarriesValidationFailure(t *testing.T) {
	var bodies []string
	baseURL := repairMock(t, &bodies, `oops not json`, `{"findings":[]}`)
	caller := stormCaller(t, baseURL)
	validate := func(a string) error {
		_, _, _, err := parseFindingsStrict(a, "clarity", 20)
		return err
	}
	_, err := caller.askValidated(context.Background(), ModelRef{Provider: "mock", Model: "m1"}, "sys", "user-msg", "seat-repair", validate)
	if err != nil {
		t.Fatalf("second attempt must pass validation, got: %v", err)
	}
	if len(bodies) != 2 {
		t.Fatalf("expected 2 provider calls, got %d", len(bodies))
	}
	last := bodies[1]
	if !strings.Contains(last, "failed validation") {
		t.Fatalf("retry prompt must carry the validation failure, got: %s", last)
	}
	if !strings.Contains(last, "no balanced JSON found") {
		t.Fatalf("retry prompt must carry the parse error, got: %s", last)
	}
	if !strings.Contains(last, "user-msg") {
		t.Fatalf("retry prompt must keep the original user message, got: %s", last)
	}
}

// Strict seat validation rides the retry budget and, when it is spent,
// hands back the last answer so the caller can salvage valid findings.
func TestStrictValidationSalvagesAfterBudget(t *testing.T) {
	var bodies []string
	bad := `{"findings":[` +
		`{"kind":"AMBIGUOUS","severity":"MAJOR","evidence":"quoted","from_line":1,"to_line":1,"quote":"q","rationale":"r","failure_scenario":"f"},` +
		`{"kind":"ECON-01","severity":"MINOR","evidence":"quoted","from_line":2,"to_line":2,"quote":"w","rationale":"x"}]}`
	baseURL := repairMock(t, &bodies, bad, bad)
	caller := stormCaller(t, baseURL)
	answer, err := caller.askValidated(context.Background(), ModelRef{Provider: "mock", Model: "m1"}, "sys", "user-msg", "seat-salvage",
		func(a string) error {
			_, _, _, perr := parseFindingsStrict(a, "economy", 20)
			return perr
		})
	if err == nil {
		t.Fatal("all-strict answers must exhaust the budget with a validation error")
	}
	var verr *validateAnswerErr
	if !errors.As(err, &verr) {
		t.Fatalf("exhaustion must be a validateAnswerErr, got %T: %v", err, err)
	}
	if answer == "" {
		t.Fatal("exhausted validation must return the last raw answer for salvage")
	}
	findings, warnings, _, perr := parseFindings(answer, "economy", 20)
	if perr != nil {
		t.Fatalf("lenient salvage parse must succeed: %v", perr)
	}
	if len(findings) != 1 || findings[0].Kind != "AMBIGUOUS" {
		t.Fatalf("salvage must keep the valid finding, got %+v", findings)
	}
	if len(warnings) != 1 {
		t.Fatalf("salvage must warn about the dropped finding, got %v", warnings)
	}
}

// Strict parse rejects a contract violation; lenient parse drops it with
// a warning and keeps the rest.
func TestParseFindingsStrictVsLenient(t *testing.T) {
	answer := `{"findings":[` +
		`{"kind":"AMBIGUOUS","severity":"MINOR","evidence":"quoted","from_line":1,"to_line":1,"quote":"q","rationale":"r"},` +
		`{"kind":"ECON-01","severity":"MINOR","evidence":"quoted","from_line":2,"to_line":2,"quote":"w","rationale":"x"}]}`
	_, _, _, err := parseFindingsStrict(answer, "economy", 20)
	if err == nil || !strings.Contains(err.Error(), "unknown kind") {
		t.Fatalf("strict parse must reject the unknown kind, got %v", err)
	}
	findings, warnings, _, err := parseFindings(answer, "economy", 20)
	if err != nil {
		t.Fatalf("lenient parse must succeed: %v", err)
	}
	if len(findings) != 1 || len(warnings) != 1 {
		t.Fatalf("lenient parse must drop one finding with one warning, got %d findings %d warnings", len(findings), len(warnings))
	}
}
