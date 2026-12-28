package autopay

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// all tests run on the business's wall clock, 29 Dec 2026 09:00
var now = time.Date(2026, 12, 29, 9, 0, 0, 0, time.Local)

func at(s string) Stamp {
	t, err := ParseStamp(s)
	if err != nil {
		panic(err)
	}
	return t
}

func day(s string) Date {
	d, err := ParseDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

func must(t *testing.T, b *Book, e Entry) Entry {
	t.Helper()
	out, err := b.Append(e, now)
	if err != nil {
		t.Fatalf("append %s: %v", e.Kind, err)
	}
	return out
}

func mandate(ref, customer string, rail Rail, amount, cap Minor, start, end string) Entry {
	return Entry{Kind: KMandate, Data: &MandateData{Ref: ref, Customer: customer, Phone: "98765 43210", Purpose: "Tuition fee",
		Rail: rail, Category: Standard, Frequency: "monthly", Start: day(start),
		Terms: Terms{Amount: amount, Cap: cap, End: day(end), DebitTime: 7 * 60}}}
}

func result(m, due string, o Outcome, reason string, amount Minor, when string) Entry {
	return Entry{Kind: KResult, Mandate: m, Due: day(due), Result: &Result{Outcome: o, Reason: reason, Amount: amount, At: at(when)}}
}

func dueOn(t *testing.T, b *Book, m, d string) Due {
	t.Helper()
	_, due, err := b.FindDue(m, day(d), now)
	if err != nil {
		t.Fatal(err)
	}
	return due
}

func newBook(t *testing.T) (*Book, string) {
	b := New()
	b.Settings.Merchant = "Vidya Tutorials"
	b.Settings.UPIID = "vidya@okbank"
	m := must(t, b, mandate("UMRN0001", "Asha Rao", UPIAutoPay, 250000, 500000, "2026-10-05", "2027-09-05"))
	return b, m.Mandate
}

// Mislead 1: a debit with no recorded result must never read as collected.
func TestNoResultIsNotCollected(t *testing.T) {
	b, m := newBook(t)
	must(t, b, result(m, "2026-10-05", Success, "", 250000, "2026-10-05 07:00"))
	r, err := b.Reconcile(day("2026-10-01"), day("2026-12-31"), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Rows) != 3 {
		t.Fatalf("want 3 dues Oct-Dec, got %d", len(r.Rows))
	}
	tot := r.Totals[0]
	if tot.Collected != 250000 || tot.DueAmount != 750000 || tot.Outstanding != 500000 || tot.NoResult != 2 || tot.NoResultAmt != 500000 {
		t.Errorf("totals wrong: %+v", tot)
	}
	if r.Rows[1].Status != "no_result" || !strings.Contains(r.Rows[1].StatusText, "NOT counted") {
		t.Errorf("Nov due should be no_result, got %s %s", r.Rows[1].Status, r.Rows[1].StatusText)
	}
	if r.Rows[1].Next.Action != "record_result" {
		t.Errorf("ladder for a missing result = %s", r.Rows[1].Next.Action)
	}
}

// Mislead 2: a return or a correction recorded late gives the same totals as in order.
func TestReplayOrderDoesNotChangeTotals(t *testing.T) {
	inOrder, m := newBook(t)
	must(t, inOrder, result(m, "2026-11-05", Success, "", 250000, "2026-11-05 07:00"))
	must(t, inOrder, result(m, "2026-11-05", Returned, "account_closed", 250000, "2026-11-08 10:00"))

	late, m2 := newBook(t)
	must(t, late, result(m2, "2026-11-05", Returned, "account_closed", 250000, "2026-11-08 10:00"))
	must(t, late, result(m2, "2026-11-05", Success, "", 250000, "2026-11-05 07:00"))

	a, b := dueOn(t, inOrder, m, "2026-11-05"), dueOn(t, late, m2, "2026-11-05")
	if a.Collected != 0 || b.Collected != 0 || a.Status != "returned" || b.Status != "returned" || a.Next.Action != b.Next.Action {
		t.Errorf("order changed the answer: %s/%d/%s vs %s/%d/%s", a.Status, a.Collected, a.Next.Action, b.Status, b.Collected, b.Next.Action)
	}
	if a.Next.Action != "remandate" {
		t.Errorf("account closed must go to re-mandate, got %s", a.Next.Action)
	}
}

func TestCorrectionSupersedesAndVoidKeepsHistory(t *testing.T) {
	b, m := newBook(t)
	wrong := must(t, b, result(m, "2026-11-05", Success, "", 25000, "2026-11-05 07:00"))
	fix := result(m, "2026-11-05", Success, "", 250000, "2026-11-05 07:00")
	fix.Supersedes = wrong.Seq
	if _, err := b.Append(fix, now); err == nil {
		t.Error("a correction with no reason must be refused")
	}
	fix.Note = "typed one zero short"
	must(t, b, fix)
	if d := dueOn(t, b, m, "2026-11-05"); d.Collected != 250000 {
		t.Errorf("corrected collected = %d", d.Collected)
	}
	if len(b.Entries) != 3 {
		t.Errorf("the wrong entry must stay in the log, got %d entries", len(b.Entries))
	}
	if _, err := b.Append(Entry{Kind: KVoid, Target: wrong.Seq, Note: "x"}, now); err == nil {
		t.Error("voiding an already corrected entry must be refused")
	}
	if _, err := b.Append(Entry{Kind: KVoid, Target: 1, Note: "mistake"}, now); err == nil {
		t.Error("voiding a mandate that still has live results must be refused")
	}
}

// Mislead 3: debits planned that cannot run must say so.
func TestBlockedDebits(t *testing.T) {
	b := New()
	b.Settings.Merchant = "Shop"
	over := must(t, b, mandate("U-OVER", "Big Bill", UPIAutoPay, 1600000, 2000000, "2027-01-10", "2027-12-31"))
	capped := must(t, b, mandate("U-CAP", "Capped", UPIAutoPay, 600000, 500000, "2027-01-10", "2027-12-31"))
	peak := mandate("U-PEAK", "Peaky", UPIAutoPay, 100000, 200000, "2027-01-10", "2027-12-31")
	peak.Data.Terms.DebitTime = 11 * 60
	pk := must(t, b, peak)
	nach := mandate("N-1", "Nach Customer", ENACH, 1600000, 2000000, "2027-01-10", "2027-12-31")
	nc := must(t, b, nach)
	ins := mandate("C-INS", "Insured", CardMandate, 1600000, 2000000, "2027-01-10", "2027-12-31")
	ins.Data.Category = HighLimit
	in := must(t, b, ins)

	check := func(m string, wantBlock string) {
		t.Helper()
		d := dueOn(t, b, m, "2027-01-10")
		found := false
		for _, f := range d.Flags {
			if f.Level == "block" && strings.Contains(f.Text, wantBlock) {
				found = true
			}
		}
		if wantBlock == "" {
			if d.blocked() {
				t.Errorf("%s should not be blocked: %+v", m, d.Flags)
			}
			return
		}
		if !found || d.Status != "blocked" {
			t.Errorf("%s: want block %q, got %s %+v", m, wantBlock, d.Status, d.Flags)
		}
	}
	check(over.Mandate, "extra authentication")
	check(capped.Mandate, "above the mandate's cap")
	check(pk.Mandate, "inside the hours 10:00-13:00")
	check(nc.Mandate, "") // RBI limit not applied to e-NACH
	check(in.Mandate, "") // Rs 16,000 is under the Rs 1 lakh high limit
	d := dueOn(t, b, nc.Mandate, "2027-01-10")
	if d.Notice.RuleSet || !hasFlag(d, "warn", "No pre-debit notice rule is set") {
		t.Errorf("e-NACH notice must be flagged as not set: %+v", d.Flags)
	}

	// boundary: exactly Rs 15,000 needs nothing extra; one paisa more does
	b2 := New()
	b2.Settings.Merchant = "Shop"
	e1 := must(t, b2, mandate("E1", "At Limit", UPIAutoPay, 1500000, 1500000, "2027-01-10", "2027-12-31"))
	e2 := must(t, b2, mandate("E2", "Over Limit", UPIAutoPay, 1500001, 1600000, "2027-01-10", "2027-12-31"))
	if dueOn(t, b2, e1.Mandate, "2027-01-10").blocked() {
		t.Error("Rs 15,000.00 exactly must not be blocked")
	}
	if !dueOn(t, b2, e2.Mandate, "2027-01-10").blocked() {
		t.Error("Rs 15,000.01 must be blocked")
	}
}

func hasFlag(d Due, level, text string) bool {
	for _, f := range d.Flags {
		if f.Level == level && strings.Contains(f.Text, text) {
			return true
		}
	}
	return false
}

func TestCancelledAndExpiredMandates(t *testing.T) {
	b, m := newBook(t)
	must(t, b, Entry{Kind: KCancel, Mandate: m, From: day("2026-12-01"), CancelBy: "customer", Note: "moved city"})
	d := dueOn(t, b, m, "2027-01-05")
	if d.Status != "blocked" || !hasFlag(d, "block", "cancelled") {
		t.Errorf("a due after cancellation must be blocked: %s %+v", d.Status, d.Flags)
	}
	if !contains(d.Next.Offer, "remandate") {
		t.Error("cancelled mandate must offer a re-mandate message")
	}
	// the calendar stops at the end date
	if ds := (&Mandate{Data: MandateData{Start: day("2026-10-05"), Frequency: "monthly"}, Versions: []Version{{Terms: Terms{End: day("2026-12-04")}}}}).DueDates(day("2026-01-01"), day("2027-12-31")); len(ds) != 2 {
		t.Errorf("dues past the end date: %v", ds)
	}
	al := b.Alerts(now)
	if len(al) == 0 || al[0].Level != "block" {
		t.Errorf("cancelled mandate alert missing: %+v", al)
	}
	b2, m2 := newBook(t)
	must(t, b2, Entry{Kind: KAmend, Mandate: m2, From: day("2026-10-05"), Terms: &Terms{Amount: 250000, Cap: 500000, End: day("2027-01-15"), DebitTime: 420}})
	al = b2.Alerts(now)
	if len(al) != 1 || !strings.Contains(al[0].Text, "in 17 days") {
		t.Errorf("expiry warning wrong: %+v", al)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Mislead 3 (history): an amendment changes the future, not the debits already recorded.
func TestAmendmentSnapshotsAndImpact(t *testing.T) {
	b, m := newBook(t)
	must(t, b, result(m, "2026-11-05", Success, "", 250000, "2026-11-05 07:00"))
	amend := Entry{Kind: KAmend, Mandate: m, From: day("2026-11-01"), Terms: &Terms{Amount: 300000, Cap: 500000, End: day("2027-09-05"), DebitTime: 420}}
	impact, err := b.Impact(amend, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(impact) == 0 || !strings.Contains(impact[0], "2026-11-05") {
		t.Errorf("a back-dated amendment must name the November debit it re-reads: %v", impact)
	}
	must(t, b, amend)
	d := dueOn(t, b, m, "2026-11-05")
	if d.Results[0].CapThen != 500000 || d.Status != "part" || d.Outstanding != 50000 {
		t.Errorf("after amendment: %s outstanding %d", d.Status, d.Outstanding)
	}
	if dueOn(t, b, m, "2026-10-05").Amount != 250000 {
		t.Error("an amendment from November changed October")
	}
	future := Entry{Kind: KAmend, Mandate: m, From: day("2027-02-01"), Terms: &Terms{Amount: 300000, Cap: 500000, End: day("2027-09-05"), DebitTime: 420}}
	if imp, _ := b.Impact(future, now); len(imp) != 0 {
		t.Errorf("a future amendment re-reads nothing, got %v", imp)
	}
}

// Mislead 4: retries respect the limit, the reason and the peak hours; unset limits plan nothing.
func TestRetryLadder(t *testing.T) {
	b, m := newBook(t)
	must(t, b, result(m, "2026-12-05", Failed, "insufficient_funds", 0, "2026-12-05 07:00"))
	d := dueOn(t, b, m, "2026-12-05")
	// hand check: 5 Dec + 1 day gap is past; 29 Dec 07:00 is before now; 30 Dec 07:00 is before now + 24 h (30 Dec 09:00); so 31 Dec 07:00
	if d.Next.Action != "retry" || d.Next.When.String() != "2026-12-31T07:00" {
		t.Errorf("first retry: %s at %s", d.Next.Action, d.Next.When)
	}
	// 24-hour notice from now (29 Dec 09:00) puts the earliest at 30 Dec 09:00; 07:00 on the 30th is too early
	if d.Next.When.Before(at("2026-12-30 09:00")) {
		t.Errorf("retry planned before a notice could go out: %s", d.Next.When)
	}
	if _, peak := InPeak(d.Next.When.Minutes(), []Window{{600, 780}, {1020, 1290}}); peak {
		t.Errorf("retry planned in peak hours: %s", d.Next.When)
	}
	for i, when := range []string{"2026-12-06 07:00", "2026-12-07 07:00", "2026-12-08 07:00"} {
		must(t, b, result(m, "2026-12-05", Failed, "insufficient_funds", 0, when))
		d = dueOn(t, b, m, "2026-12-05")
		if i < 2 && d.Next.Action != "retry" {
			t.Errorf("after retry %d want another retry, got %s", i+1, d.Next.Action)
		}
	}
	if d.Next.Action != "paylink" || !strings.Contains(d.Next.Text, "3 of 3") {
		t.Errorf("after 1 attempt + 3 retries: %s %s", d.Next.Action, d.Next.Text)
	}

	// revoked: no retry at all
	b2, m2 := newBook(t)
	must(t, b2, result(m2, "2026-12-05", Failed, "mandate_revoked", 0, "2026-12-05 07:00"))
	if d := dueOn(t, b2, m2, "2026-12-05"); d.Next.Action != "remandate" || !contains(d.Next.Offer, "paylink") {
		t.Errorf("revoked: %s %v", d.Next.Action, d.Next.Offer)
	}

	// a revoked mandate: the next month's debit must not read as planned
	if d := dueOn(t, b2, m2, "2027-01-05"); d.Status != "blocked" || !hasFlag(d, "block", "later debits will fail too") || !contains(d.Next.Offer, "remandate") {
		t.Errorf("debit after a revocation reads as fine: %s %+v", d.Status, d.Flags)
	}
	must(t, b2, result(m2, "2026-12-05", Success, "", 250000, "2026-12-20 07:00"))
	if d := dueOn(t, b2, m2, "2027-01-05"); hasFlag(d, "block", "later debits will fail too") {
		t.Error("a later success means the mandate works again; the block must lift")
	}

	// e-NACH: no limit set, so no retry is planned
	b3 := New()
	b3.Settings.Merchant = "Shop"
	n := must(t, b3, mandate("N-9", "Nach", ENACH, 100000, 200000, "2026-12-05", "2027-12-05"))
	must(t, b3, result(n.Mandate, "2026-12-05", Failed, "insufficient_funds", 0, "2026-12-05 07:00"))
	if d := dueOn(t, b3, n.Mandate, "2026-12-05"); d.Next.Action != "paylink" || !strings.Contains(d.Next.Text, "No retry limit is set") {
		t.Errorf("e-NACH unset limit: %s %s", d.Next.Action, d.Next.Text)
	}
	b3.Settings.Rules = map[string]string{"enach.retries": "1"}
	if d := dueOn(t, b3, n.Mandate, "2026-12-05"); d.Next.Action != "retry" {
		t.Errorf("owner-set e-NACH retry limit not used: %s", d.Next.Action)
	}

	// a retry that would fall after the mandate ends goes to re-mandate
	b4 := New()
	b4.Settings.Merchant = "Shop"
	e := must(t, b4, mandate("U-END", "Ending", UPIAutoPay, 100000, 200000, "2026-12-29", "2026-12-29"))
	must(t, b4, result(e.Mandate, "2026-12-29", Failed, "technical", 0, "2026-12-29 07:00"))
	if d := dueOn(t, b4, e.Mandate, "2026-12-29"); d.Next.Action != "remandate" {
		t.Errorf("retry past the end: %s", d.Next.Action)
	}
}

// Notice timing: less than 24 hours, or a passed deadline, blocks the debit.
func TestPreDebitNotice(t *testing.T) {
	b := New()
	b.Settings.Merchant = "Shop"
	m := must(t, b, mandate("U-N", "Notice Person", UPIAutoPay, 100000, 200000, "2026-12-30", "2027-12-30")).Mandate
	d := dueOn(t, b, m, "2026-12-30") // planned 30 Dec 07:00, deadline 29 Dec 07:00, now 29 Dec 09:00
	if !hasFlag(d, "block", "deadline") || d.Status != "blocked" {
		t.Errorf("passed notice deadline must block: %+v", d.Flags)
	}
	must(t, b, Entry{Kind: KNotice, Mandate: m, Due: day("2026-12-30"), At: at("2026-12-29 08:00"), Via: "gateway"})
	d = dueOn(t, b, m, "2026-12-30")
	if !hasFlag(d, "block", "Earliest debit: Wed 30 Dec 2026, 08:00") {
		t.Errorf("notice at 08:00 for a 07:00 debit must block: %+v", d.Flags)
	}
	if _, err := b.Append(Entry{Kind: KNotice, Mandate: m, Due: day("2027-01-30"), At: at("2026-12-29 10:00")}, now); err == nil {
		t.Error("a notice in the future must be refused")
	}
	if _, err := b.Append(Entry{Kind: KNotice, Mandate: m, Due: day("2027-01-31"), At: at("2026-12-29 08:00")}, now); err == nil {
		t.Error("a notice for a date that is not a debit date must be refused")
	}
	// FASTag/NCMC top-up: no notice needed
	tt := mandate("U-TAG", "Fleet", UPIAutoPay, 100000, 200000, "2026-12-30", "2027-12-30")
	tt.Data.Category = TransitTopUp
	tg := must(t, b, tt).Mandate
	if d := dueOn(t, b, tg, "2026-12-30"); d.blocked() || d.Notice.Required {
		t.Errorf("transit top-up must not need a notice: %+v", d.Flags)
	}
}

func TestSkipThisDebit(t *testing.T) {
	b, m := newBook(t)
	must(t, b, Entry{Kind: KSkip, Mandate: m, Due: day("2026-12-05"), Note: "customer travelling"})
	d := dueOn(t, b, m, "2026-12-05")
	if d.Status != "skipped" || d.Outstanding != 250000 || !contains(d.Next.Offer, "paylink") {
		t.Errorf("skip: %s %d %v", d.Status, d.Outstanding, d.Next.Offer)
	}
	r, _ := b.Reconcile(day("2026-12-01"), day("2026-12-31"), now)
	if r.Totals[0].Skipped != 1 || r.Totals[0].Collected != 0 {
		t.Errorf("skip totals: %+v", r.Totals[0])
	}
}

// Mislead 5: a prepared message is never shown as sent.
func TestPreparedIsNotSent(t *testing.T) {
	b, m := newBook(t)
	must(t, b, result(m, "2026-12-05", Failed, "mandate_revoked", 0, "2026-12-05 07:00"))
	mm, d, err := b.FindDue(m, day("2026-12-05"), now)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := Compose("paylink", mm, d, b.Settings)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.PayLink, "am=2500.00") || !strings.Contains(msg.Text, "₹2,500.00") || !strings.HasPrefix(msg.WhatsApp, "https://wa.me/919876543210") {
		t.Errorf("pay link message: %+v", msg)
	}
	prep := must(t, b, Entry{Kind: KMessage, Mandate: m, Due: day("2026-12-05"), Message: &msg})
	d = dueOn(t, b, m, "2026-12-05")
	if !d.Messages[0].Sent.Zero() || !strings.Contains(d.Next.Text, "NOT marked sent") {
		t.Errorf("prepared shown as sent: %+v %s", d.Messages[0], d.Next.Text)
	}
	must(t, b, Entry{Kind: KSent, Target: prep.Seq})
	d = dueOn(t, b, m, "2026-12-05")
	if d.Messages[0].Sent.Zero() || !strings.Contains(d.Next.Text, "marked the pay link sent") {
		t.Errorf("sent not shown: %s", d.Next.Text)
	}
	if _, err := b.Append(Entry{Kind: KSent, Target: prep.Seq}, now); err == nil {
		t.Error("marking sent twice must be refused")
	}
	must(t, b, result(m, "2026-12-05", PaidOutside, "", 250000, "2026-12-28 18:00"))
	if d := dueOn(t, b, m, "2026-12-05"); d.Status != "collected" {
		t.Errorf("paid by link: %s", d.Status)
	}
	// no UPI ID, no pay link
	b.Settings.UPIID = ""
	if _, err := Compose("paylink", mm, Due{Outstanding: 100, Date: day("2026-12-05")}, b.Settings); err == nil {
		t.Error("a pay link without a UPI ID must be refused")
	}
}

// Mislead 6: one customer typed two ways, and rupees never added to pesos.
func TestLookAlikesAndCurrencies(t *testing.T) {
	b, _ := newBook(t)
	must(t, b, mandate("UMRN0002", "asha  rao.", UPIAutoPay, 250000, 500000, "2026-10-05", "2027-09-05"))
	found := false
	for _, a := range b.Alerts(now) {
		if strings.Contains(a.Text, "same customer") {
			found = true
		}
	}
	if !found {
		t.Error("look-alike customer not flagged")
	}
	if _, err := b.Append(mandate("umrn 0001", "Other", UPIAutoPay, 1, 1, "2026-10-05", "2027-09-05"), now); err == nil {
		t.Error("the same mandate reference typed differently must be refused")
	}
	ph := mandate("GC-1", "Maria Santos", GCashAutoPay, 150000, 200000, "2026-12-01", "2027-12-01")
	ph.Data.Phone = "0917 123 4567"
	p := must(t, b, ph).Mandate
	must(t, b, result(p, "2026-12-01", Success, "", 150000, "2026-12-01 07:00"))
	r, _ := b.Reconcile(day("2026-12-01"), day("2026-12-31"), now)
	if len(r.Totals) != 2 || r.Totals[0].Currency != INR || r.Totals[1].Currency != PHP || r.Totals[1].Collected != 150000 {
		t.Errorf("currencies mixed: %+v", r.Totals)
	}
}

func TestOverCollectedAndResultValidation(t *testing.T) {
	b, m := newBook(t)
	must(t, b, result(m, "2026-11-05", Success, "", 250000, "2026-11-05 07:00"))
	must(t, b, result(m, "2026-11-05", Success, "", 250000, "2026-11-05 07:05"))
	d := dueOn(t, b, m, "2026-11-05")
	if d.Over != 250000 || !hasFlag(d, "warn", "double debit") {
		t.Errorf("double debit not flagged: %+v", d)
	}
	if _, err := b.Append(result(m, "2026-11-06", Success, "", 1, "2026-11-06 07:00"), now); err == nil {
		t.Error("a result on a date that is not a debit date must be refused")
	}
	if _, err := b.Append(result(m, "2026-12-05", Success, "", 1, "2026-12-30 07:00"), now); err == nil {
		t.Error("a result dated in the future must be refused")
	}
	if _, err := b.Append(result(m, "2026-12-05", Failed, "", 0, "2026-12-05 07:00"), now); err == nil {
		t.Error("a failure with no reason must be refused")
	}
	must(t, b, result(m, "2026-12-05", Waived, "", 250000, "2026-12-20 10:00"))
	if d := dueOn(t, b, m, "2026-12-05"); d.Status != "waived" || d.Collected != 0 || d.Next.Action != "none" {
		t.Errorf("waived: %s %d", d.Status, d.Collected)
	}
}

func TestImportResultsAllOrNothing(t *testing.T) {
	b, _ := newBook(t)
	csvText := "mandate_ref,due_date,outcome,amount,debit_at,reason,gateway_ref\n" +
		"UMRN0001,2026-10-05,success,\"2,500\",2026-10-05 07:00,,TXN1\n" +
		"UMRN0001,2026-11-05,failed,2500,2026-11-05 07:00,insufficient_funds,TXN2\n" +
		"UMRN9999,2026-11-05,success,2500,2026-11-05 07:00,,TXN3\n"
	if _, _, err := b.ImportResults(strings.NewReader(csvText), now); err == nil || !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("a bad row must refuse the file and name its line: %v", err)
	}
	if len(b.Entries) != 1 {
		t.Fatalf("a refused import changed the log")
	}
	good := strings.Join(strings.Split(csvText, "\n")[:3], "\n")
	n, _, err := b.ImportResults(strings.NewReader(good), now)
	if err != nil || n != 2 {
		t.Fatalf("import: %d %v", n, err)
	}
	n, skipped, err := b.ImportResults(strings.NewReader(good), now)
	if err != nil || n != 0 || len(skipped) != 2 {
		t.Errorf("re-import must skip duplicates: %d %v %v", n, skipped, err)
	}
	if _, _, err := b.ImportResults(strings.NewReader("mandate_ref,due_date,outcome,amount,debit_at\nUMRN0001,2026-12-05,success,\"1,5\",2026-12-05 07:00\n"), now); err == nil {
		t.Error("a misgrouped amount must refuse the import")
	}
}

func TestBookRoundTripsThroughJSON(t *testing.T) {
	b, m := newBook(t)
	must(t, b, result(m, "2026-11-05", Success, "", 250000, "2026-11-05 07:00"))
	raw, _ := json.Marshal(b)
	back := New()
	if err := json.Unmarshal(raw, back); err != nil {
		t.Fatal(err)
	}
	if d := dueOn(t, back, m, "2026-11-05"); d.Collected != 250000 || d.Planned.String() != "2026-11-05T07:00" {
		t.Errorf("round trip lost data: %+v", d)
	}
}

// Reviewer: a return recorded with no success under it (the success sits in a
// report not yet imported, or the return is on the wrong debit) made the debit
// read as twice its amount owed, and the pay link asked the customer for double.
func TestReturnWithoutSuccessIsNotADoubleDebt(t *testing.T) {
	b, m := newBook(t)
	must(t, b, result(m, "2026-11-05", Returned, "technical", 250000, "2026-11-08 10:00"))
	mm, d, err := b.FindDue(m, day("2026-11-05"), now)
	if err != nil {
		t.Fatal(err)
	}
	if d.Collected != 0 || d.Outstanding != 250000 || !hasFlag(d, "warn", "returned than as collected") {
		t.Errorf("return alone: collected %d, outstanding %d, flags %+v", d.Collected, d.Outstanding, d.Flags)
	}
	msg, err := Compose("paylink", mm, d, b.Settings)
	if err != nil || msg.Amount != 250000 {
		t.Errorf("pay link amount %d, %v", msg.Amount, err)
	}
	r, _ := b.Reconcile(day("2026-11-01"), day("2026-11-30"), now)
	if r.Totals[0].Collected != 0 || r.Totals[0].Outstanding != 250000 {
		t.Errorf("totals: %+v", r.Totals[0])
	}
	must(t, b, result(m, "2026-11-05", Success, "", 250000, "2026-11-05 07:00"))
	if d := dueOn(t, b, m, "2026-11-05"); d.Collected != 0 || d.Outstanding != 250000 || hasFlag(d, "warn", "returned than as collected") {
		t.Errorf("with its success: collected %d, outstanding %d, flags %+v", d.Collected, d.Outstanding, d.Flags)
	}
}

// Reviewer: past debits after a cancellation read "no result recorded, check
// your gateway" and asked for a result and a notice that cannot exist.
func TestPastDebitsOnACancelledMandate(t *testing.T) {
	b, m := newBook(t) // monthly from 5 Oct 2026; now 29 Dec 2026
	must(t, b, result(m, "2026-10-05", Success, "", 250000, "2026-10-05 07:00"))
	must(t, b, Entry{Kind: KCancel, Mandate: m, From: day("2026-11-01"), CancelBy: "customer", Note: "revoked in app"})
	d := dueOn(t, b, m, "2026-12-05")
	if d.Status != "cancelled" || d.Next.Action != "remandate" || !contains(d.Next.Offer, "paylink") || len(d.Flags) != 1 {
		t.Errorf("past due on a cancelled mandate: %s %s %v %+v", d.Status, d.Next.Action, d.Next.Offer, d.Flags)
	}
	r, _ := b.Reconcile(day("2026-10-01"), day("2026-12-31"), now)
	tot := r.Totals[0]
	if tot.Cancelled != 2 || tot.CancelledAmt != 500000 || tot.NoResult != 0 || tot.Outstanding != 500000 {
		t.Errorf("totals: %+v", tot)
	}
	if d := dueOn(t, b, m, "2027-01-05"); d.Status != "blocked" {
		t.Errorf("an upcoming due on a cancelled mandate stays blocked, got %s", d.Status)
	}
}
