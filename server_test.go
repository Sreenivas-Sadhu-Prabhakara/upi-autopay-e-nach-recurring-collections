package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/upi-autopay-e-nach-recurring-collections/internal/autopay"
)

var clock = time.Date(2026, 12, 29, 9, 0, 0, 0, time.Local)

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "book.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	ui := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<!DOCTYPE html><title>t</title>")}}
	return NewServer(store, ui, func() time.Time { return clock }), path
}

func do(t *testing.T, srv *Server, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if s, ok := body.(string); ok {
		reader = strings.NewReader(s)
	} else if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(method, target, reader))
	return rec
}

var asha = map[string]any{"kind": "mandate", "ref": "UMRN1", "rail": "upi_autopay", "customer": "Asha Rao", "phone": "9876543210",
	"purpose": "AMC", "category": "standard", "frequency": "monthly", "start": "2026-11-05", "amount": "2,500", "cap": "5,000",
	"end": "2027-11-05", "debitTime": "07:00"}

func TestServerFlowRestartAndCSV(t *testing.T) {
	srv, path := newTestServer(t)
	if rec := do(t, srv, "GET", "/", nil); rec.Code != 200 {
		t.Fatalf("GET / = %d", rec.Code)
	}
	if rec := do(t, srv, "POST", "/api/entry", asha); rec.Code != 200 {
		t.Fatalf("add mandate: %d %s", rec.Code, rec.Body)
	}
	res := map[string]any{"kind": "result", "mandate": "M1", "due": "2026-11-05", "outcome": "success", "amount": "2,500.00", "at": "2026-11-05 07:00"}
	if rec := do(t, srv, "POST", "/api/entry", res); rec.Code != 200 {
		t.Fatalf("result: %d %s", rec.Code, rec.Body)
	}
	bad := map[string]any{"kind": "result", "mandate": "M1", "due": "2026-12-05", "outcome": "success", "amount": "25,00", "at": "2026-12-05 07:00"}
	if rec := do(t, srv, "POST", "/api/entry", bad); rec.Code != 400 || !strings.Contains(rec.Body.String(), "25,00") {
		t.Errorf("a misgrouped amount must be refused naming it: %d %s", rec.Code, rec.Body)
	}
	// restart: a new store on the same file sees the same thing
	store2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := NewServer(store2, fstest.MapFS{}, func() time.Time { return clock })
	rec := do(t, srv2, "GET", "/api/recon?from=2026-11-01&to=2026-12-31", nil)
	var r autopay.Recon
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Totals) != 1 || r.Totals[0].Collected != 250000 || r.Totals[0].NoResult != 1 {
		t.Errorf("after restart: %+v", r.Totals)
	}
	csv := do(t, srv2, "GET", "/api/recon.csv?from=2026-11-01&to=2026-12-31", nil)
	if !strings.Contains(csv.Body.String(), "2026-11-05,2026-11-05T07:00,Asha Rao,UMRN1,UPI AutoPay,INR,2500.00,2500.00") {
		t.Errorf("csv: %s", csv.Body)
	}
	if strings.Contains(csv.Header().Get("Content-Disposition"), "Asha") {
		t.Error("a customer's name must not appear in an exported filename")
	}
}

func TestBackdatedAmendmentNeedsConfirm(t *testing.T) {
	srv, _ := newTestServer(t)
	do(t, srv, "POST", "/api/entry", asha)
	do(t, srv, "POST", "/api/entry", map[string]any{"kind": "result", "mandate": "M1", "due": "2026-11-05", "outcome": "success", "amount": "2500", "at": "2026-11-05 07:00"})
	amend := map[string]any{"kind": "amend", "mandate": "M1", "from": "2026-11-05", "amount": "3000", "cap": "5000", "end": "2027-11-05", "debitTime": "07:00"}
	rec := do(t, srv, "POST", "/api/entry", amend)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "2026-11-05") {
		t.Fatalf("want 409 naming the November debit, got %d %s", rec.Code, rec.Body)
	}
	amend["confirm"] = true
	if rec := do(t, srv, "POST", "/api/entry", amend); rec.Code != 200 {
		t.Fatalf("confirmed: %d %s", rec.Code, rec.Body)
	}
}

func TestMessagePreparedAndSettingsValidated(t *testing.T) {
	srv, _ := newTestServer(t)
	do(t, srv, "POST", "/api/entry", asha)
	do(t, srv, "POST", "/api/entry", map[string]any{"kind": "result", "mandate": "M1", "due": "2026-12-05", "outcome": "failed", "reason": "account_closed", "at": "2026-12-05 07:00"})
	if rec := do(t, srv, "POST", "/api/message", map[string]any{"mandate": "M1", "due": "2026-12-05", "purpose": "paylink"}); rec.Code != 400 {
		t.Errorf("a pay link with no business name or UPI ID must be refused: %d", rec.Code)
	}
	if rec := do(t, srv, "PUT", "/api/settings", map[string]any{"merchant": "Shop", "upiId": "not a vpa", "expiryWarnDays": 30, "retryGapDays": 1}); rec.Code != 400 {
		t.Errorf("bad UPI ID accepted: %d", rec.Code)
	}
	if rec := do(t, srv, "PUT", "/api/settings", map[string]any{"merchant": "Shop", "upiId": "shop@okbank", "expiryWarnDays": 30, "retryGapDays": 1,
		"rules": map[string]string{"enach.retries": "two"}}); rec.Code != 400 {
		t.Errorf("a non-number retry limit accepted: %d", rec.Code)
	}
	if rec := do(t, srv, "PUT", "/api/settings", map[string]any{"merchant": "Shop", "upiId": "shop@okbank", "expiryWarnDays": 30, "retryGapDays": 1}); rec.Code != 200 {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
	rec := do(t, srv, "POST", "/api/message", map[string]any{"mandate": "M1", "due": "2026-12-05", "purpose": "paylink"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "upi://pay?pa=shop@okbank") {
		t.Fatalf("pay link: %d %s", rec.Code, rec.Body)
	}
	lad := do(t, srv, "GET", "/api/ladder", nil).Body.String()
	if !strings.Contains(lad, "NOT marked sent") {
		t.Errorf("ladder must say the prepared message is not sent: %s", lad)
	}
}

func TestImportEndpointRefusesBadFile(t *testing.T) {
	srv, _ := newTestServer(t)
	do(t, srv, "POST", "/api/entry", asha)
	rec := do(t, srv, "POST", "/api/import", "mandate_ref,due_date,outcome,amount,debit_at\nUMRN1,2026-11-05,sucess,2500,2026-11-05 07:00\n")
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "line 2") {
		t.Errorf("a misspelt outcome must refuse the import: %d %s", rec.Code, rec.Body)
	}
}

func TestEmptyOrDamagedDataFileIsRefused(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"empty.json": "", "cut.json": `{"settings":{"merchant":"x"},"entries":[{"seq":1,`} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenStore(path); err == nil {
			t.Errorf("%s opened as a new book", name)
		}
	}
}

func TestFailedWriteChangesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := OpenStore(filepath.Join(dir, "book.json"))
	if err != nil {
		t.Fatal(err)
	}
	name := func() (n string) { s.Read(func(b *autopay.Book) { n = b.Settings.Merchant }); return }
	set := func(to string, fail error) error {
		return s.Write(func(b *autopay.Book) error { b.Settings.Merchant = to; return fail })
	}
	if err := set("Good", nil); err != nil {
		t.Fatal(err)
	}
	if err := set("Rejected", errors.New("no")); err == nil || name() != "Good" {
		t.Fatalf("a rejected edit left %q in memory", name())
	}
	os.RemoveAll(dir)
	os.WriteFile(dir, nil, 0o600) // the folder is now a file, so every save fails
	if err := set("Unsaved", nil); err == nil || name() != "Good" {
		t.Fatalf("a failed save left %q in memory", name())
	}
}
