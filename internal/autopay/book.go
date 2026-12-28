package autopay

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Kind is what an entry in the log records.
type Kind string

const (
	KMandate Kind = "mandate" // a mandate as the customer registered it
	KAmend   Kind = "amend"   // the customer changed its terms, from a date
	KCancel  Kind = "cancel"  // the whole mandate revoked or cancelled, from a date
	KSkip    Kind = "skip"    // the customer opted out of one debit
	KNotice  Kind = "notice"  // the pre-debit notice for one debit went out (owner-confirmed)
	KResult  Kind = "result"  // what happened when a debit was presented, or money paid another way
	KMessage Kind = "message" // a pay-link or re-mandate message PREPARED (not sent)
	KSent    Kind = "sent"    // the owner says they sent a prepared message
	KVoid    Kind = "void"    // an entry made in error; it stays in the log, marked void
)

// Frequency is how often a mandate debits.
type Frequency string

var frequencies = map[Frequency]struct {
	days, months int
	label        string
}{
	"weekly": {7, 0, "Weekly"}, "fortnightly": {14, 0, "Fortnightly"}, "monthly": {0, 1, "Monthly"},
	"bimonthly": {0, 2, "Every two months"}, "quarterly": {0, 3, "Quarterly"},
	"halfyearly": {0, 6, "Half-yearly"}, "yearly": {0, 12, "Yearly"},
}

// Outcome of one presentation of a debit, or of money that came in another way.
type Outcome string

const (
	Success     Outcome = "success"
	Failed      Outcome = "failed"
	Returned    Outcome = "returned"     // reversed after it first showed as successful
	PaidOutside Outcome = "paid_outside" // paid by pay link, cash or transfer, not through the mandate
	Waived      Outcome = "waived"       // the owner forgives what is left; never counted as collected
)

// Reasons a debit failed or was returned, and whether retrying can help.
var reasons = map[string]struct {
	label     string
	retryable bool
}{
	"insufficient_funds": {"Insufficient funds", true},
	"technical":          {"Technical or bank-side failure", true},
	"other":              {"Other / not stated", true},
	"limit_exceeded":     {"Above the mandate's cap or the extra-authentication limit", false},
	"mandate_revoked":    {"Mandate revoked or paused by the customer", false},
	"mandate_expired":    {"Mandate expired", false},
	"account_closed":     {"Account closed, blocked or frozen", false},
	"invalid_mandate":    {"Mandate not found or not valid at the bank", false},
}

// Terms are what an amendment can change.
type Terms struct {
	Amount    Minor `json:"amount"`    // what is expected each cycle
	Cap       Minor `json:"cap"`       // the mandate's maximum per debit
	End       Date  `json:"end"`       // the last day the mandate is valid
	DebitTime int   `json:"debitTime"` // planned time of each debit, minutes after midnight
}

// MandateData is a mandate as registered.
type MandateData struct {
	Ref       string    `json:"ref"` // UMRN, mandate or subscription ID
	Customer  string    `json:"customer"`
	Phone     string    `json:"phone"`
	Purpose   string    `json:"purpose"` // the reason printed on the notice
	Rail      Rail      `json:"rail"`
	Category  Category  `json:"category"`
	Frequency Frequency `json:"frequency"`
	Start     Date      `json:"start"` // the first debit date; later ones follow from it
	Terms     Terms     `json:"terms"`
}

// Result is one debit outcome. CapThen and AmountThen are copied from the
// mandate terms in force for that due when the result is recorded, so a
// later amendment cannot make a past debit read differently.
type Result struct {
	Outcome    Outcome `json:"outcome"`
	Reason     string  `json:"reason,omitempty"`
	Amount     Minor   `json:"amount"`
	At         Stamp   `json:"at"` // when it happened, as the owner or the gateway says
	GatewayRef string  `json:"gatewayRef,omitempty"`
	CapThen    Minor   `json:"capThen"`
	AmountThen Minor   `json:"amountThen"`
}

// Message is a prepared message: the text and the links the owner taps.
type Message struct {
	Purpose  string `json:"purpose"` // "paylink" or "remandate"
	Amount   Minor  `json:"amount,omitempty"`
	Text     string `json:"text"`
	WhatsApp string `json:"whatsapp,omitempty"`
	SMS      string `json:"sms,omitempty"`
	PayLink  string `json:"payLink,omitempty"`
}

// Entry is one line of the append-only log. Recorded is the tool's own clock
// when the line was saved; every other date is what the owner asserts.
type Entry struct {
	Seq        int          `json:"seq"`
	Kind       Kind         `json:"kind"`
	Recorded   time.Time    `json:"recorded"`
	Mandate    string       `json:"mandate,omitempty"`
	Due        Date         `json:"due,omitempty"`
	From       Date         `json:"from,omitempty"`
	Data       *MandateData `json:"data,omitempty"`
	Terms      *Terms       `json:"terms,omitempty"`
	CancelBy   string       `json:"cancelBy,omitempty"`
	Result     *Result      `json:"result,omitempty"`
	At         Stamp        `json:"at,omitempty"` // a notice's or a sent message's time
	Via        string       `json:"via,omitempty"`
	Message    *Message     `json:"message,omitempty"`
	Target     int          `json:"target,omitempty"`     // the message a "sent" marks, or the entry a "void" voids
	Supersedes int          `json:"supersedes,omitempty"` // this entry corrects that one
	Note       string       `json:"note,omitempty"`
}

// Settings are the owner's own details and rule figures.
type Settings struct {
	Merchant      string            `json:"merchant"`
	UPIID         string            `json:"upiId"`
	PHPayLink     string            `json:"phPayLink"`
	MandateLinkIN string            `json:"mandateLinkIn"`
	MandateLinkPH string            `json:"mandateLinkPh"`
	ExpiryWarn    int               `json:"expiryWarnDays"`
	RetryGap      int               `json:"retryGapDays"`
	Rules         map[string]string `json:"rules"`
}

// Book is everything the data file holds.
type Book struct {
	Settings Settings `json:"settings"`
	Entries  []Entry  `json:"entries"`
}

// New is an empty book with the tool's own conventions (not anybody's rule).
func New() *Book {
	return &Book{Settings: Settings{ExpiryWarn: 30, RetryGap: 1, Rules: map[string]string{}}, Entries: []Entry{}}
}

// Normalise fills what an older or hand-edited file may lack.
func (b *Book) Normalise() {
	if b.Entries == nil {
		b.Entries = []Entry{}
	}
	if b.Settings.Rules == nil {
		b.Settings.Rules = map[string]string{}
	}
	if b.Settings.ExpiryWarn <= 0 {
		b.Settings.ExpiryWarn = 30
	}
	if b.Settings.RetryGap <= 0 {
		b.Settings.RetryGap = 1
	}
}

// Version is one set of terms and the day it took effect.
type Version struct {
	From  Date  `json:"from"`
	Terms Terms `json:"terms"`
	Seq   int   `json:"seq"`
}

// Mandate is a mandate as the log now says it stands.
type Mandate struct {
	ID         string      `json:"id"`
	Seq        int         `json:"seq"` // the live registration entry
	Data       MandateData `json:"data"`
	Currency   Currency    `json:"currency"`
	Versions   []Version   `json:"versions"`
	CancelFrom Date        `json:"cancelFrom"`
	CancelBy   string      `json:"cancelBy"`
	CancelNote string      `json:"cancelNote"`
}

// TermsOn is the terms in force on a day.
func (m *Mandate) TermsOn(d Date) Terms {
	t := m.Versions[0].Terms
	for _, v := range m.Versions {
		if !v.From.After(d) {
			t = v.Terms
		}
	}
	return t
}

func (m *Mandate) lastEnd() Date {
	end := m.Versions[0].Terms.End
	for _, v := range m.Versions {
		if v.Terms.End.After(end) {
			end = v.Terms.End
		}
	}
	return end
}

// Cancelled reports whether no debit can run on a day.
func (m *Mandate) Cancelled(d Date) bool { return !m.CancelFrom.Zero() && !d.Before(m.CancelFrom) }

// DueDates lists the mandate's debit dates inside [from, to]. Each date comes
// from the start date and the frequency; a date is in only when the terms in
// force on it still hold the mandate valid.
func (m *Mandate) DueDates(from, to Date) []Date {
	f := frequencies[m.Data.Frequency]
	limit := m.lastEnd()
	if to.Before(limit) {
		limit = to
	}
	var out []Date
	for n := 0; n < 10000; n++ {
		d := m.Data.Start.AddDays(n * f.days)
		if f.months > 0 {
			d = m.Data.Start.AddMonths(n * f.months)
		}
		if d.After(limit) {
			break
		}
		if !d.Before(from) && !d.After(m.TermsOn(d).End) {
			out = append(out, d)
		}
	}
	return out
}

// IsDue reports whether a day is one of the mandate's debit dates.
func (m *Mandate) IsDue(d Date) bool {
	for _, x := range m.DueDates(d, d) {
		if x == d {
			return true
		}
	}
	return false
}

// DueKey names one debit: a mandate and its due date.
type DueKey struct {
	Mandate string
	Due     Date
}

// State is the log replayed.
type State struct {
	Mandates map[string]*Mandate
	Order    []string
	Dead     map[int]string // seq -> "void" or "superseded by #n"
	Results  map[DueKey][]Entry
	Notices  map[DueKey][]Entry
	Skips    map[DueKey]Entry
	Messages map[DueKey][]Entry
	Sent     map[int]Entry // message seq -> its live "sent" entry
}

// Replay works the state out from the log. Nothing in it depends on the order
// entries were recorded in except where the owner's own dates tie.
func (b *Book) Replay() *State {
	s := &State{Mandates: map[string]*Mandate{}, Dead: map[int]string{}, Results: map[DueKey][]Entry{},
		Notices: map[DueKey][]Entry{}, Skips: map[DueKey]Entry{}, Messages: map[DueKey][]Entry{}, Sent: map[int]Entry{}}
	for _, e := range b.Entries {
		if e.Kind == KVoid {
			s.Dead[e.Target] = "void: " + e.Note
		}
	}
	for _, e := range b.Entries {
		if e.Supersedes > 0 && s.Dead[e.Seq] == "" {
			s.Dead[e.Supersedes] = fmt.Sprintf("corrected by #%d", e.Seq)
		}
	}
	live := func(e Entry) bool { return s.Dead[e.Seq] == "" && e.Kind != KVoid }
	for _, e := range b.Entries {
		if e.Kind == KMandate && live(e) {
			ri, _ := info(e.Data.Rail)
			m, ok := s.Mandates[e.Mandate]
			if !ok {
				m = &Mandate{ID: e.Mandate}
				s.Mandates[e.Mandate] = m
				s.Order = append(s.Order, e.Mandate)
			}
			m.Seq, m.Data, m.Currency = e.Seq, *e.Data, ri.currency
		}
	}
	var amends []Entry
	for _, e := range b.Entries {
		if !live(e) {
			continue
		}
		key := DueKey{e.Mandate, e.Due}
		switch e.Kind {
		case KAmend:
			amends = append(amends, e)
		case KCancel:
			if m := s.Mandates[e.Mandate]; m != nil && (m.CancelFrom.Zero() || e.From.Before(m.CancelFrom)) {
				m.CancelFrom, m.CancelBy, m.CancelNote = e.From, e.CancelBy, e.Note
			}
		case KResult:
			s.Results[key] = append(s.Results[key], e)
		case KNotice:
			s.Notices[key] = append(s.Notices[key], e)
		case KSkip:
			s.Skips[key] = e
		case KMessage:
			s.Messages[key] = append(s.Messages[key], e)
		case KSent:
			s.Sent[e.Target] = e
		}
	}
	for _, m := range s.Mandates {
		m.Versions = []Version{{From: m.Data.Start, Terms: m.Data.Terms, Seq: m.Seq}}
	}
	sort.SliceStable(amends, func(i, j int) bool {
		if amends[i].From != amends[j].From {
			return amends[i].From.Before(amends[j].From)
		}
		return amends[i].Seq < amends[j].Seq
	})
	for _, e := range amends {
		if m := s.Mandates[e.Mandate]; m != nil {
			m.Versions = append(m.Versions, Version{From: e.From, Terms: *e.Terms, Seq: e.Seq})
		}
	}
	for k, list := range s.Results {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Result.At != list[j].Result.At {
				return list[i].Result.At.Before(list[j].Result.At)
			}
			return list[i].Seq < list[j].Seq
		})
		s.Results[k] = list
	}
	return s
}

// Append validates an entry against the log as it stands, stamps it and adds
// it. Nothing is ever changed or removed: a mistake is voided or corrected by
// a new entry that names the one it replaces.
func (b *Book) Append(e Entry, now time.Time) (Entry, error) {
	s := b.Replay()
	wall := Wall(now)
	e.Seq = len(b.Entries) + 1
	if len(b.Entries) > 0 && b.Entries[len(b.Entries)-1].Seq >= e.Seq {
		e.Seq = b.Entries[len(b.Entries)-1].Seq + 1
	}
	e.Recorded = now.UTC().Truncate(time.Second)
	e.Note = strings.TrimSpace(e.Note)

	var target *Entry
	if e.Supersedes > 0 {
		target = b.find(e.Supersedes)
		if target == nil || target.Kind != e.Kind || target.Kind == KVoid || target.Kind == KSent {
			return Entry{}, fmt.Errorf("entry #%d is not an entry of this kind that can be corrected", e.Supersedes)
		}
		if why := s.Dead[target.Seq]; why != "" {
			return Entry{}, fmt.Errorf("entry #%d is already %s", target.Seq, why)
		}
		if e.Note == "" {
			return Entry{}, fmt.Errorf("say why entry #%d is being corrected", target.Seq)
		}
		if e.Kind == KMandate {
			e.Mandate = target.Mandate
		} else if e.Mandate != target.Mandate {
			return Entry{}, fmt.Errorf("a correction must stay on the same mandate as entry #%d", target.Seq)
		}
	}

	needMandate := func() (*Mandate, error) {
		m := s.Mandates[e.Mandate]
		if m == nil {
			return nil, fmt.Errorf("no mandate %q on the register", e.Mandate)
		}
		return m, nil
	}
	needDue := func(m *Mandate) error {
		if e.Due.Zero() {
			return fmt.Errorf("pick which debit (its due date)")
		}
		if !m.IsDue(e.Due) {
			return fmt.Errorf("%s is not a debit date of mandate %s on its calendar", e.Due, m.Data.Ref)
		}
		return nil
	}

	switch e.Kind {
	case KMandate:
		if e.Data == nil {
			return Entry{}, fmt.Errorf("the mandate's details are missing")
		}
		if err := checkMandate(e.Data); err != nil {
			return Entry{}, err
		}
		for _, id := range s.Order {
			m := s.Mandates[id]
			if id != e.Mandate && normal(m.Data.Ref) == normal(e.Data.Ref) {
				return Entry{}, fmt.Errorf("mandate reference %q is already on the register for %s (as %q)", e.Data.Ref, m.Data.Customer, m.Data.Ref)
			}
		}
		if target == nil {
			e.Mandate = fmt.Sprintf("M%d", e.Seq)
		}
		e.Due, e.From = Date{}, Date{}
	case KAmend:
		m, err := needMandate()
		if err != nil {
			return Entry{}, err
		}
		if e.Terms == nil || e.From.Zero() {
			return Entry{}, fmt.Errorf("an amendment needs new terms and the date they apply from")
		}
		if e.From.Before(m.Data.Start) {
			return Entry{}, fmt.Errorf("the change cannot apply before the mandate's first debit on %s", m.Data.Start)
		}
		if err := checkTerms(*e.Terms, m.Data.Start); err != nil {
			return Entry{}, err
		}
	case KCancel:
		m, err := needMandate()
		if err != nil {
			return Entry{}, err
		}
		if e.From.Zero() {
			return Entry{}, fmt.Errorf("give the date the cancellation took effect")
		}
		if e.CancelBy != "customer" && e.CancelBy != "merchant" && e.CancelBy != "bank" {
			return Entry{}, fmt.Errorf("say who cancelled: customer, merchant or bank")
		}
		_ = m
	case KSkip, KNotice:
		m, err := needMandate()
		if err != nil {
			return Entry{}, err
		}
		if err := needDue(m); err != nil {
			return Entry{}, err
		}
		if e.Kind == KNotice {
			if e.At.Zero() {
				return Entry{}, fmt.Errorf("give the date and time the notice went out")
			}
			if e.At.After(wall) {
				return Entry{}, fmt.Errorf("a notice cannot be recorded as sent at %s, which is later than now", e.At.Pretty())
			}
		}
	case KResult:
		m, err := needMandate()
		if err != nil {
			return Entry{}, err
		}
		if err := needDue(m); err != nil {
			return Entry{}, err
		}
		r := e.Result
		if r == nil {
			return Entry{}, fmt.Errorf("the result is missing")
		}
		switch r.Outcome {
		case Success, PaidOutside, Waived:
			r.Reason = ""
		case Failed, Returned:
			if _, ok := reasons[r.Reason]; !ok {
				return Entry{}, fmt.Errorf("pick the reason the bank or gateway gave")
			}
		default:
			return Entry{}, fmt.Errorf("%q is not an outcome", r.Outcome)
		}
		if r.At.Zero() {
			return Entry{}, fmt.Errorf("give the date and time of the debit")
		}
		if r.At.After(wall) {
			return Entry{}, fmt.Errorf("a result cannot be dated %s, later than now", r.At.Pretty())
		}
		if r.Amount <= 0 {
			if r.Outcome == Failed {
				r.Amount = m.TermsOn(e.Due).Amount
			} else {
				return Entry{}, fmt.Errorf("give the amount")
			}
		}
		t := m.TermsOn(e.Due)
		r.CapThen, r.AmountThen = t.Cap, t.Amount
		r.GatewayRef = strings.TrimSpace(r.GatewayRef)
	case KMessage:
		m, err := needMandate()
		if err != nil {
			return Entry{}, err
		}
		if err := needDue(m); err != nil {
			return Entry{}, err
		}
		if e.Message == nil || e.Message.Text == "" {
			return Entry{}, fmt.Errorf("the message is empty")
		}
	case KSent:
		msg := b.find(e.Target)
		if msg == nil || msg.Kind != KMessage || s.Dead[msg.Seq] != "" {
			return Entry{}, fmt.Errorf("entry #%d is not a live prepared message", e.Target)
		}
		if _, done := s.Sent[msg.Seq]; done && target == nil {
			return Entry{}, fmt.Errorf("message #%d is already marked sent", msg.Seq)
		}
		if e.At.Zero() {
			e.At = wall
		}
		if e.At.After(wall) {
			return Entry{}, fmt.Errorf("a message cannot be marked sent at %s, later than now", e.At.Pretty())
		}
		if e.At.Before(Wall(msg.Recorded)) {
			return Entry{}, fmt.Errorf("a message cannot be sent before it was prepared (%s)", Wall(msg.Recorded).Pretty())
		}
		e.Mandate, e.Due = msg.Mandate, msg.Due
	case KVoid:
		t := b.find(e.Target)
		if t == nil || t.Kind == KVoid {
			return Entry{}, fmt.Errorf("entry #%d cannot be voided", e.Target)
		}
		if why := s.Dead[t.Seq]; why != "" {
			return Entry{}, fmt.Errorf("entry #%d is already %s", t.Seq, why)
		}
		if e.Note == "" {
			return Entry{}, fmt.Errorf("say why entry #%d is being voided", t.Seq)
		}
		if t.Kind == KMandate {
			for _, x := range b.Entries {
				if x.Mandate == t.Mandate && x.Seq != t.Seq && s.Dead[x.Seq] == "" && x.Kind != KVoid {
					return Entry{}, fmt.Errorf("mandate %s still has live entries (first #%d): void those first, or cancel the mandate instead", t.Data.Ref, x.Seq)
				}
			}
		}
		e.Mandate, e.Due = t.Mandate, t.Due
	default:
		return Entry{}, fmt.Errorf("%q is not a kind of entry", e.Kind)
	}
	b.Entries = append(b.Entries, e)
	return e, nil
}

func (b *Book) find(seq int) *Entry {
	for i := range b.Entries {
		if b.Entries[i].Seq == seq {
			return &b.Entries[i]
		}
	}
	return nil
}

func checkMandate(d *MandateData) error {
	d.Ref, d.Customer, d.Purpose = strings.TrimSpace(d.Ref), strings.TrimSpace(d.Customer), strings.TrimSpace(d.Purpose)
	d.Phone = strings.TrimSpace(d.Phone)
	ri, ok := info(d.Rail)
	if !ok {
		return fmt.Errorf("pick the rail the mandate runs on")
	}
	switch {
	case d.Ref == "":
		return fmt.Errorf("the mandate reference (UMRN or mandate ID) is needed: it is how the bank names this mandate")
	case d.Customer == "":
		return fmt.Errorf("the customer's name is needed")
	case d.Start.Zero():
		return fmt.Errorf("give the first debit date")
	}
	if _, ok := frequencies[d.Frequency]; !ok {
		return fmt.Errorf("pick how often it debits")
	}
	if d.Phone != "" {
		if _, err := NormaliseMobile(d.Phone, ri.currency); err != nil {
			return err
		}
	}
	if ri.rbi {
		if d.Category != Standard && d.Category != HighLimit && d.Category != TransitTopUp {
			return fmt.Errorf("pick what the mandate pays for: it decides the extra-authentication limit")
		}
	} else {
		d.Category = Standard
	}
	return checkTerms(d.Terms, d.Start)
}

func checkTerms(t Terms, start Date) error {
	switch {
	case t.Amount <= 0:
		return fmt.Errorf("give the amount due each cycle")
	case t.Cap <= 0:
		return fmt.Errorf("give the mandate's amount cap (the most it allows per debit)")
	case t.End.Zero():
		return fmt.Errorf("give the date the mandate's validity ends")
	case t.End.Before(start):
		return fmt.Errorf("the mandate ends on %s, before its first debit on %s", t.End, start)
	case t.DebitTime < 0 || t.DebitTime >= 24*60:
		return fmt.Errorf("the debit time must be a time of day")
	}
	return nil
}

// normal folds case, spaces and punctuation so "Asha Rao", "asha  rao" and
// "Asha.Rao" compare equal.
func normal(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ReasonLabel prints a reason code.
func ReasonLabel(code string) string {
	if r, ok := reasons[code]; ok {
		return r.label
	}
	return code
}

// Retryable reports whether retrying can help after this reason.
func Retryable(code string) bool { return reasons[code].retryable }

// Choices lists the pickers' values for the interface.
func Choices() map[string]any {
	var fr, rs []map[string]string
	for _, k := range []Frequency{"weekly", "fortnightly", "monthly", "bimonthly", "quarterly", "halfyearly", "yearly"} {
		fr = append(fr, map[string]string{"value": string(k), "label": frequencies[k].label})
	}
	for _, k := range []string{"insufficient_funds", "technical", "other", "limit_exceeded", "mandate_revoked", "mandate_expired", "account_closed", "invalid_mandate"} {
		rs = append(rs, map[string]string{"value": k, "label": reasons[k].label, "retry": fmt.Sprint(reasons[k].retryable)})
	}
	return map[string]any{"frequencies": fr, "reasons": rs, "rails": RailLabels()}
}
