package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/upi-autopay-e-nach-recurring-collections/internal/autopay"
)

const maxBodyBytes = 4 << 20 // 4 MiB

// Server is the local web interface and its JSON API over one Store. All
// same-origin on the loopback address; no outbound request of any kind.
type Server struct {
	store *Store
	ui    fs.FS
	mux   *http.ServeMux
	now   func() time.Time // the clock, read at the moment of each request
}

// NewServer builds the router.
func NewServer(store *Store, ui fs.FS, now func() time.Time) *Server {
	s := &Server{store: store, ui: ui, mux: http.NewServeMux(), now: now}
	s.mux.Handle("GET /", http.FileServerFS(ui))
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/calendar", s.handleCalendar)
	s.mux.HandleFunc("GET /api/recon", s.handleRecon)
	s.mux.HandleFunc("GET /api/recon.csv", s.handleReconCSV)
	s.mux.HandleFunc("GET /api/ladder", s.handleLadder)
	s.mux.HandleFunc("GET /api/log", s.handleLog)
	s.mux.HandleFunc("POST /api/entry", s.handleEntry)
	s.mux.HandleFunc("POST /api/message", s.handleMessage)
	s.mux.HandleFunc("POST /api/import", s.handleImport)
	s.mux.HandleFunc("PUT /api/settings", s.handleSettings)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

// ---------- reads ----------

type mandateView struct {
	*autopay.Mandate
	RailLabel string `json:"railLabel"`
	Live      bool   `json:"live"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	out := map[string]any{"now": autopay.Wall(now), "today": autopay.Wall(now).Date(), "dataFile": s.store.Path(), "choices": autopay.Choices(),
		"resultColumns": autopay.ResultColumns}
	var err error
	s.store.Read(func(b *autopay.Book) {
		out["settings"] = b.Settings
		var rules []autopay.RailRules
		rules, err = autopay.AllRules(b.Settings.Rules)
		out["rules"] = rules
		st := b.Replay()
		today := autopay.Wall(now).Date()
		list := []mandateView{}
		for _, id := range st.Order {
			m := st.Mandates[id]
			rr, _ := autopay.Rules(m.Data.Rail, b.Settings.Rules)
			list = append(list, mandateView{m, rr.Label, !m.Cancelled(today) && !m.TermsOn(today).End.Before(today)})
		}
		out["mandates"] = list
		out["alerts"] = b.Alerts(now)
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func rangeParams(r *http.Request, now time.Time) (autopay.Date, autopay.Date, error) {
	today := autopay.Wall(now).Date()
	from, err := autopay.ParseDate(r.URL.Query().Get("from"))
	if err != nil {
		return from, from, err
	}
	to, err := autopay.ParseDate(r.URL.Query().Get("to"))
	if err != nil {
		return from, to, err
	}
	if from.Zero() {
		from = today.AddDays(-30)
	}
	if to.Zero() {
		to = today.AddDays(30)
	}
	if to.Before(from) {
		return from, to, fmt.Errorf("the range ends on %s, before it starts on %s", to, from)
	}
	if from.DaysUntil(to) > 3700 {
		return from, to, errors.New("pick a range of ten years or less")
	}
	return from, to, nil
}

func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	from, to, err := rangeParams(r, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var rows []autopay.Due
	s.store.Read(func(b *autopay.Book) { rows, err = b.Calendar(from, to, now) })
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "rows": rows})
}

func (s *Server) recon(r *http.Request) (autopay.Recon, error) {
	now := s.now()
	from, to, err := rangeParams(r, now)
	if err != nil {
		return autopay.Recon{}, err
	}
	var out autopay.Recon
	s.store.Read(func(b *autopay.Book) { out, err = b.Reconcile(from, to, now) })
	return out, err
}

func (s *Server) handleRecon(w http.ResponseWriter, r *http.Request) {
	out, err := s.recon(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleReconCSV(w http.ResponseWriter, r *http.Request) {
	out, err := s.recon(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var buf bytes.Buffer
	if err := autopay.WriteReconCSV(&buf, out); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="autopay-reconciliation-%s-to-%s.csv"`, out.From, out.To))
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleLadder(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	var dues []autopay.Due
	var alerts []autopay.Alert
	var err error
	s.store.Read(func(b *autopay.Book) { dues, alerts, err = b.Ladder(now) })
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dues": dues, "alerts": alerts})
}

func (s *Server) handleLog(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	s.store.Read(func(b *autopay.Book) {
		st := b.Replay()
		list := make([]autopay.Entry, len(b.Entries))
		copy(list, b.Entries)
		for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
			list[i], list[j] = list[j], list[i]
		}
		out["entries"] = list
		out["dead"] = st.Dead
		refs := map[string]string{}
		for id, m := range st.Mandates {
			refs[id] = m.Data.Ref + " · " + m.Data.Customer
		}
		out["mandates"] = refs
	})
	writeJSON(w, http.StatusOK, out)
}

// ---------- writes ----------

// entryRequest is what the interface posts. Amounts, dates and times arrive
// as the owner typed them and are parsed here, in one place.
type entryRequest struct {
	Kind       string `json:"kind"`
	Mandate    string `json:"mandate"`
	Due        string `json:"due"`
	From       string `json:"from"`
	At         string `json:"at"`
	Via        string `json:"via"`
	CancelBy   string `json:"cancelBy"`
	Target     int    `json:"target"`
	Supersedes int    `json:"supersedes"`
	Note       string `json:"note"`
	Confirm    bool   `json:"confirm"`
	Ref        string `json:"ref"`
	Customer   string `json:"customer"`
	Phone      string `json:"phone"`
	Purpose    string `json:"purpose"`
	Rail       string `json:"rail"`
	Category   string `json:"category"`
	Frequency  string `json:"frequency"`
	Start      string `json:"start"`
	Amount     string `json:"amount"`
	Cap        string `json:"cap"`
	End        string `json:"end"`
	DebitTime  string `json:"debitTime"`
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason"`
	GatewayRef string `json:"gatewayRef"`
}

func amount(label, raw string, optional bool) (autopay.Minor, error) {
	if optional && strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	v, err := autopay.ParseAmount(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", label, err)
	}
	return v, nil
}

func (q entryRequest) terms() (*autopay.Terms, error) {
	var t autopay.Terms
	var err error
	if t.Amount, err = amount("amount due each cycle", q.Amount, false); err != nil {
		return nil, err
	}
	if t.Cap, err = amount("mandate cap", q.Cap, false); err != nil {
		return nil, err
	}
	if t.End, err = autopay.ParseDate(q.End); err != nil {
		return nil, err
	}
	if t.DebitTime, err = autopay.ParseClock(q.DebitTime); err != nil {
		return nil, fmt.Errorf("debit time: %w", err)
	}
	return &t, nil
}

func (q entryRequest) entry() (autopay.Entry, error) {
	e := autopay.Entry{Kind: autopay.Kind(q.Kind), Mandate: strings.TrimSpace(q.Mandate), Via: strings.TrimSpace(q.Via),
		CancelBy: q.CancelBy, Target: q.Target, Supersedes: q.Supersedes, Note: q.Note}
	var err error
	if e.Due, err = autopay.ParseDate(q.Due); err != nil {
		return e, err
	}
	if e.From, err = autopay.ParseDate(q.From); err != nil {
		return e, err
	}
	if e.At, err = autopay.ParseStamp(q.At); err != nil {
		return e, err
	}
	switch e.Kind {
	case autopay.KMandate:
		d := &autopay.MandateData{Ref: q.Ref, Customer: q.Customer, Phone: q.Phone, Purpose: q.Purpose,
			Rail: autopay.Rail(q.Rail), Category: autopay.Category(q.Category), Frequency: autopay.Frequency(q.Frequency)}
		if d.Start, err = autopay.ParseDate(q.Start); err != nil {
			return e, err
		}
		t, err := q.terms()
		if err != nil {
			return e, err
		}
		d.Terms, e.Data = *t, d
	case autopay.KAmend:
		if e.Terms, err = q.terms(); err != nil {
			return e, err
		}
	case autopay.KResult:
		res := &autopay.Result{Outcome: autopay.Outcome(q.Outcome), Reason: q.Reason, GatewayRef: q.GatewayRef}
		if res.Amount, err = amount("amount", q.Amount, res.Outcome == autopay.Failed); err != nil {
			return e, err
		}
		if res.At, err = autopay.ParseStamp(q.At); err != nil {
			return e, err
		}
		e.Result, e.At = res, autopay.Stamp{}
	case autopay.KMessage:
		return e, errors.New("messages are prepared through /api/message")
	}
	return e, nil
}

// impactKinds re-read debits already acted on, so the owner confirms them.
func needsImpact(e autopay.Entry) bool {
	return e.Kind == autopay.KAmend || e.Kind == autopay.KCancel || e.Kind == autopay.KVoid || e.Supersedes > 0
}

func (s *Server) handleEntry(w http.ResponseWriter, r *http.Request) {
	var q entryRequest
	if err := decodeBody(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	e, err := q.entry()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	now := s.now()
	var saved autopay.Entry
	var impact []string
	err = s.store.Write(func(b *autopay.Book) error {
		if needsImpact(e) && !q.Confirm {
			var ierr error
			if impact, ierr = b.Impact(e, now); ierr != nil {
				return ierr
			}
			if len(impact) > 0 {
				return errNeedsConfirm
			}
		}
		var aerr error
		saved, aerr = b.Append(e, now)
		return aerr
	})
	if errors.Is(err, errNeedsConfirm) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "This changes debits already acted on. Read the list, then confirm to save.", "impact": impact})
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

var errNeedsConfirm = errors.New("needs confirmation")

type messageRequest struct {
	Mandate string `json:"mandate"`
	Due     string `json:"due"`
	Purpose string `json:"purpose"`
}

func (s *Server) handleMessage(w http.ResponseWriter, r *http.Request) {
	var q messageRequest
	if err := decodeBody(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	due, err := autopay.ParseDate(q.Due)
	if err != nil || due.Zero() {
		writeError(w, http.StatusBadRequest, errors.New("pick the debit the message is about"))
		return
	}
	now := s.now()
	var saved autopay.Entry
	err = s.store.Write(func(b *autopay.Book) error {
		m, d, err := b.FindDue(q.Mandate, due, now)
		if err != nil {
			return err
		}
		msg, err := autopay.Compose(q.Purpose, m, d, b.Settings)
		if err != nil {
			return err
		}
		saved, err = b.Append(autopay.Entry{Kind: autopay.KMessage, Mandate: m.ID, Due: due, Message: &msg}, now)
		return err
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("that file is too large to import: %w", err))
		return
	}
	now := s.now()
	var added int
	var skipped []string
	err = s.store.Write(func(b *autopay.Book) error {
		var ierr error
		added, skipped, ierr = b.ImportResults(bytes.NewReader(body), now)
		return ierr
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if skipped == nil {
		skipped = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "skipped": skipped})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in autopay.Settings
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	in.Merchant, in.UPIID = strings.TrimSpace(in.Merchant), strings.TrimSpace(in.UPIID)
	in.PHPayLink, in.MandateLinkIN, in.MandateLinkPH = strings.TrimSpace(in.PHPayLink), strings.TrimSpace(in.MandateLinkIN), strings.TrimSpace(in.MandateLinkPH)
	if in.UPIID != "" {
		if err := autopay.ValidUPIID(in.UPIID); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	for _, link := range []string{in.PHPayLink, in.MandateLinkIN, in.MandateLinkPH} {
		if link != "" && !strings.HasPrefix(link, "https://") {
			writeError(w, http.StatusBadRequest, fmt.Errorf("%q: a link must start with https://", link))
			return
		}
	}
	if in.ExpiryWarn < 1 || in.ExpiryWarn > 365 || in.RetryGap < 1 || in.RetryGap > 30 {
		writeError(w, http.StatusBadRequest, errors.New("the expiry warning must be 1 to 365 days and the retry gap 1 to 30 days"))
		return
	}
	if in.Rules == nil {
		in.Rules = map[string]string{}
	}
	for k, v := range in.Rules {
		if strings.TrimSpace(v) == "" {
			delete(in.Rules, k)
		}
	}
	if err := autopay.ValidateOverrides(in.Rules); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.Write(func(b *autopay.Book) error { b.Settings = in; return nil }); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.handleState(w, r)
}

// ---------- plumbing ----------

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("could not read the request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
