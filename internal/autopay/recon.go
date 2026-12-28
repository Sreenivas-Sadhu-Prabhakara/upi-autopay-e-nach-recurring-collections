package autopay

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Totals is one currency's reconciliation. Rupees and pesos are never added together.
type Totals struct {
	Currency      Currency `json:"currency"`
	DueCount      int      `json:"dueCount"`
	DueAmount     Minor    `json:"dueAmount"` // debits whose planned time has passed
	Collected     Minor    `json:"collected"`
	Waived        Minor    `json:"waived"`
	Outstanding   Minor    `json:"outstanding"`
	Over          Minor    `json:"over"`
	Failed        int      `json:"failed"`
	FailedAmt     Minor    `json:"failedAmount"`
	Returned      int      `json:"returned"`
	ReturnedAmt   Minor    `json:"returnedAmount"`
	Skipped       int      `json:"skipped"`
	SkippedAmt    Minor    `json:"skippedAmount"`
	Cancelled     int      `json:"cancelled"` // past debits on a cancelled mandate
	CancelledAmt  Minor    `json:"cancelledAmount"`
	NoResult      int      `json:"noResult"`
	NoResultAmt   Minor    `json:"noResultAmount"`
	Blocked       int      `json:"blocked"`
	BlockedAmt    Minor    `json:"blockedAmount"`
	UpcomingCount int      `json:"upcomingCount"`
	UpcomingAmt   Minor    `json:"upcomingAmount"`
}

// Recon is the reconciliation of a date range.
type Recon struct {
	From   Date     `json:"from"`
	To     Date     `json:"to"`
	AsOf   Stamp    `json:"asOf"`
	Rows   []Due    `json:"rows"`
	Totals []Totals `json:"totals"`
}

// Reconcile sets every expected debit in the range against what was recorded.
// A debit with no recorded result is counted as NOT collected, never as fine.
func (b *Book) Reconcile(from, to Date, now time.Time) (Recon, error) {
	rows, err := b.Calendar(from, to, now)
	if err != nil {
		return Recon{}, err
	}
	wall := Wall(now)
	byCur := map[Currency]*Totals{}
	for _, d := range rows {
		t := byCur[d.Currency]
		if t == nil {
			t = &Totals{Currency: d.Currency}
			byCur[d.Currency] = t
		}
		t.Collected += d.Collected
		t.Waived += d.Waived
		t.Over += d.Over
		if d.Planned.After(wall) && d.Collected == 0 && len(d.Results) == 0 {
			t.UpcomingCount++
			t.UpcomingAmt += d.Amount
			if d.Status == "blocked" {
				t.Blocked++
				t.BlockedAmt += d.Amount
			}
			continue
		}
		t.DueCount++
		t.DueAmount += d.Amount
		t.Outstanding += d.Outstanding
		switch d.Status {
		case "failed", "part":
			t.Failed++
			t.FailedAmt += d.Outstanding
		case "returned":
			t.Returned++
			t.ReturnedAmt += d.Outstanding
		case "skipped":
			t.Skipped++
			t.SkippedAmt += d.Outstanding
		case "cancelled":
			t.Cancelled++
			t.CancelledAmt += d.Outstanding
		case "no_result":
			t.NoResult++
			t.NoResultAmt += d.Outstanding
		}
	}
	out := Recon{From: from, To: to, AsOf: wall, Rows: rows, Totals: []Totals{}}
	for _, c := range []Currency{INR, PHP} {
		if t := byCur[c]; t != nil {
			out.Totals = append(out.Totals, *t)
		}
	}
	return out, nil
}

// Alert is about a mandate as a whole rather than one debit.
type Alert struct {
	Mandate  string   `json:"mandate"`
	Ref      string   `json:"ref"`
	Customer string   `json:"customer"`
	Level    string   `json:"level"`
	Text     string   `json:"text"`
	Offer    []string `json:"offer"`
	Due      Date     `json:"due,omitempty"` // the debit a message would be attached to
}

// Alerts are mandates that end soon or have ended, are cancelled, or look
// like a second mandate for the same customer.
func (b *Book) Alerts(now time.Time) []Alert {
	s := b.Replay()
	today := Wall(now).Date()
	out := []Alert{}
	var live []*Mandate
	for _, id := range s.Order {
		m := s.Mandates[id]
		end := m.TermsOn(today).End
		if today.Before(m.Data.Start) {
			end = m.Data.Terms.End
		}
		dues := m.DueDates(m.Data.Start, end)
		var lastDue Date
		if len(dues) > 0 {
			lastDue = dues[len(dues)-1]
		}
		a := Alert{Mandate: m.ID, Ref: m.Data.Ref, Customer: m.Data.Customer, Offer: []string{}, Due: lastDue}
		switch {
		case m.Cancelled(today):
			a.Level, a.Text = "block", fmt.Sprintf("Cancelled by the %s from %s. Debits after that cannot run.", m.CancelBy, m.CancelFrom.Pretty())
			if m.CancelNote != "" {
				a.Text += " Note: " + m.CancelNote
			}
			a.Offer = []string{"remandate"}
			if d := firstDueOnOrAfter(m, m.CancelFrom); !d.Zero() {
				a.Due = d
			}
		case end.Before(today):
			a.Level, a.Text = "warn", "Ended on "+end.Pretty()+". If the service continues, ask for a new mandate."
			a.Offer = []string{"remandate"}
		case today.DaysUntil(end) <= b.Settings.ExpiryWarn:
			a.Level, a.Text = "warn", fmt.Sprintf("Ends on %s, in %d days. Ask for a new mandate before then if the service continues.", end.Pretty(), today.DaysUntil(end))
			a.Offer = []string{"remandate"}
		}
		if a.Text != "" {
			if a.Due.Zero() {
				a.Offer = []string{}
			}
			out = append(out, a)
		}
		if !m.Cancelled(today) && !end.Before(today) {
			live = append(live, m)
		}
	}
	// two live mandates that look like one customer can debit the same person twice
	for i := 0; i < len(live); i++ {
		for j := i + 1; j < len(live); j++ {
			a, c := live[i], live[j]
			same := normal(a.Data.Customer) == normal(c.Data.Customer)
			pa, _ := NormaliseMobile(a.Data.Phone, a.Currency)
			pc, _ := NormaliseMobile(c.Data.Phone, c.Currency)
			if pa != "" && pa == pc {
				same = true
			}
			if same {
				out = append(out, Alert{Mandate: c.ID, Ref: c.Data.Ref, Customer: c.Data.Customer, Level: "warn", Offer: []string{},
					Text: fmt.Sprintf("Looks like the same customer as %q (mandate %s): two live mandates can debit one person twice. If it is one customer, cancel the extra mandate.", a.Data.Customer, a.Data.Ref)})
			}
		}
	}
	return out
}

func firstDueOnOrAfter(m *Mandate, d Date) Date {
	if ds := m.DueDates(d, d.AddDays(400)); len(ds) > 0 {
		return ds[0]
	}
	return Date{}
}

// Ladder is every debit up to a week ahead that still needs something done,
// oldest first, after the mandate alerts.
func (b *Book) Ladder(now time.Time) ([]Due, []Alert, error) {
	from, ok := b.earliest()
	to := Wall(now).Date().AddDays(7)
	if !ok || to.Before(from) {
		return []Due{}, b.Alerts(now), nil
	}
	all, err := b.Calendar(from, to, now)
	if err != nil {
		return nil, nil, err
	}
	out := []Due{}
	for _, d := range all {
		if d.Next.Action != "none" {
			out = append(out, d)
		}
	}
	return out, b.Alerts(now), nil
}

// earliest is the first debit date of any mandate on the register.
func (b *Book) earliest() (Date, bool) {
	s := b.Replay()
	var from Date
	for _, id := range s.Order {
		if st := s.Mandates[id].Data.Start; from.Zero() || st.Before(from) {
			from = st
		}
	}
	return from, !from.Zero()
}

// Impact names the debits already acted on whose expected amount, cap or
// status would change if the entry were saved — an amendment or correction
// dated into the past re-reads them, so the owner must see which before
// confirming.
func (b *Book) Impact(e Entry, now time.Time) ([]string, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	trial := New()
	if err := json.Unmarshal(raw, trial); err != nil {
		return nil, err
	}
	if _, err := trial.Append(e, now); err != nil {
		return nil, err
	}
	end := Wall(now).Date()
	from, _ := trial.earliest()
	if f, ok := b.earliest(); ok && f.Before(from) {
		from = f
	}
	if end.Before(from) {
		return nil, nil
	}
	before, err := b.Calendar(from, end, now)
	if err != nil {
		return nil, err
	}
	after, err := trial.Calendar(from, end, now)
	if err != nil {
		return nil, err
	}
	was := map[DueKey]Due{}
	for _, d := range before {
		was[DueKey{d.Mandate, d.Date}] = d
	}
	var out []string
	for _, d := range after {
		w, ok := was[DueKey{d.Mandate, d.Date}]
		if !ok {
			continue
		}
		var parts []string
		if w.Amount != d.Amount {
			parts = append(parts, "expected "+Format(w.Amount, d.Currency)+" -> "+Format(d.Amount, d.Currency))
		}
		if w.Cap != d.Cap {
			parts = append(parts, "cap "+Format(w.Cap, d.Currency)+" -> "+Format(d.Cap, d.Currency))
		}
		if w.Status != d.Status {
			parts = append(parts, fmt.Sprintf("status %q -> %q", w.Status, d.Status))
		}
		if len(parts) > 0 {
			out = append(out, d.Customer+", due "+d.Date.String()+": "+strings.Join(parts, ", "))
		}
		delete(was, DueKey{d.Mandate, d.Date})
	}
	for _, w := range was {
		if len(w.Results) > 0 {
			out = append(out, fmt.Sprintf("%s, due %s: drops off the calendar but has %d recorded result(s)", w.Customer, w.Date, len(w.Results)))
		}
	}
	sort.Strings(out)
	return out, nil
}

// ---------- CSV ----------

// ResultColumns is this tool's own import layout for debit results. It is not
// any gateway's or NPCI's format: reshape your gateway report into it.
var ResultColumns = []string{"mandate_ref", "due_date", "outcome", "amount", "debit_at", "reason", "gateway_ref"}

// ImportResults reads a results CSV and appends every row, or none: one bad
// row refuses the whole file and every problem is named with its line.
// A row that repeats a recorded gateway reference for the same debit and
// outcome is skipped and reported, so re-importing an overlapping report is safe.
func (b *Book) ImportResults(r io.Reader, now time.Time) (added int, skipped []string, err error) {
	rd := csv.NewReader(r)
	rd.FieldsPerRecord = -1
	rd.TrimLeadingSpace = true
	rows, err := rd.ReadAll()
	if err != nil {
		return 0, nil, fmt.Errorf("the file is not readable CSV: %w", err)
	}
	if len(rows) < 2 {
		return 0, nil, fmt.Errorf("the file has no rows under its header")
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, need := range []string{"mandate_ref", "due_date", "outcome", "amount", "debit_at"} {
		if _, ok := col[need]; !ok {
			return 0, nil, fmt.Errorf("the header has no %q column; the columns are %s", need, strings.Join(ResultColumns, ","))
		}
	}
	get := func(row []string, name string) string {
		if i, ok := col[name]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	s := b.Replay()
	byRef := map[string]string{}
	for _, id := range s.Order {
		byRef[normal(s.Mandates[id].Data.Ref)] = id
	}
	seen := map[string]bool{}
	for _, list := range s.Results {
		for _, e := range list {
			if e.Result.GatewayRef != "" {
				seen[e.Mandate+"|"+e.Due.String()+"|"+string(e.Result.Outcome)+"|"+normal(e.Result.GatewayRef)] = true
			}
		}
	}
	trial := *b
	trial.Entries = append([]Entry{}, b.Entries...)
	var problems []string
	for i, row := range rows[1:] {
		line := i + 2
		if strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		id, ok := byRef[normal(get(row, "mandate_ref"))]
		if !ok {
			problems = append(problems, fmt.Sprintf("line %d: no mandate %q on the register", line, get(row, "mandate_ref")))
			continue
		}
		due, err1 := ParseDate(get(row, "due_date"))
		at, err2 := ParseStamp(get(row, "debit_at"))
		amount, err3 := ParseAmount(get(row, "amount"))
		if e := firstErr(err1, err2, err3); e != nil {
			problems = append(problems, fmt.Sprintf("line %d: %v", line, e))
			continue
		}
		outcome := Outcome(strings.ToLower(get(row, "outcome")))
		gw := get(row, "gateway_ref")
		key := id + "|" + due.String() + "|" + string(outcome) + "|" + normal(gw)
		if gw != "" && seen[key] {
			skipped = append(skipped, fmt.Sprintf("line %d: already recorded (gateway reference %s)", line, gw))
			continue
		}
		seen[key] = gw != ""
		e := Entry{Kind: KResult, Mandate: id, Due: due, Note: "imported from CSV",
			Result: &Result{Outcome: outcome, Reason: strings.ToLower(get(row, "reason")), Amount: amount, At: at, GatewayRef: gw}}
		if _, err := trial.Append(e, now); err != nil {
			problems = append(problems, fmt.Sprintf("line %d: %v", line, err))
		}
	}
	if len(problems) > 0 {
		return 0, skipped, fmt.Errorf("nothing was imported, fix these and import again:\n%s", strings.Join(problems, "\n"))
	}
	added = len(trial.Entries) - len(b.Entries)
	b.Entries = trial.Entries
	return added, skipped, nil
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// WriteReconCSV writes a reconciliation, amounts as plain decimals with the
// currency in its own column.
func WriteReconCSV(w io.Writer, r Recon) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"due_date", "planned_at", "customer", "mandate_ref", "rail", "currency", "expected", "collected", "waived", "outstanding", "status", "attempts", "flags"})
	for _, d := range r.Rows {
		var flags []string
		for _, f := range d.Flags {
			if f.Level != "info" {
				flags = append(flags, f.Text)
			}
		}
		_ = cw.Write([]string{d.Date.String(), d.Planned.String(), safeCell(d.Customer), safeCell(d.Ref), d.RailLabel, string(d.Currency),
			d.Amount.Plain(), d.Collected.Plain(), d.Waived.Plain(), d.Outstanding.Plain(), d.StatusText, fmt.Sprint(d.Presentations), safeCell(strings.Join(flags, " | "))})
	}
	cw.Flush()
	return cw.Error()
}

// safeCell stops a spreadsheet reading a typed name as a formula.
func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
