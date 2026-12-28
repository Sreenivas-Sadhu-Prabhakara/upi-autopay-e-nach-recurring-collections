package autopay

import (
	"fmt"
	"sort"
	"time"
)

// Flag is something about one debit the owner must see. "block" means the
// debit will not run as planned; "warn" needs a look; "info" is context.
type Flag struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	Rule  string `json:"rule"`
}

// Step is the next thing to do about a debit.
type Step struct {
	Action string   `json:"action"` // none, notice, fix, record_result, retry, paylink, remandate, wait
	Text   string   `json:"text"`
	When   Stamp    `json:"when,omitempty"`
	Offer  []string `json:"offer"` // messages the owner may prepare: paylink, remandate
}

type ResultView struct {
	Seq         int     `json:"seq"`
	Outcome     Outcome `json:"outcome"`
	Reason      string  `json:"reason"`
	ReasonLabel string  `json:"reasonLabel"`
	Amount      Minor   `json:"amount"`
	At          Stamp   `json:"at"`
	GatewayRef  string  `json:"gatewayRef"`
	CapThen     Minor   `json:"capThen"`
}

type MessageView struct {
	Seq      int    `json:"seq"`
	Purpose  string `json:"purpose"`
	Amount   Minor  `json:"amount"`
	Text     string `json:"text"`
	WhatsApp string `json:"whatsapp"`
	SMS      string `json:"sms"`
	PayLink  string `json:"payLink"`
	Prepared Stamp  `json:"prepared"`
	Sent     Stamp  `json:"sent"` // zero: prepared only, NOT sent
}

// NoticeView is the pre-debit notice for one debit: whether it is needed,
// what it must say, and when it went out.
type NoticeView struct {
	Required bool   `json:"required"`
	RuleSet  bool   `json:"ruleSet"`
	Hours    int    `json:"hours"`
	Exempt   string `json:"exempt,omitempty"`
	SentAt   Stamp  `json:"sentAt"`
	SentSeq  int    `json:"sentSeq"`
	Via      string `json:"via"`
	Deadline Stamp  `json:"deadline"`
	Merchant string `json:"merchant"`
	Amount   string `json:"amount"`
	When     string `json:"when"`
	Ref      string `json:"ref"`
	Reason   string `json:"reason"`
}

// Due is one expected debit and everything known about it.
type Due struct {
	Mandate       string        `json:"mandate"`
	Ref           string        `json:"ref"`
	Customer      string        `json:"customer"`
	Rail          Rail          `json:"rail"`
	RailLabel     string        `json:"railLabel"`
	Currency      Currency      `json:"currency"`
	Date          Date          `json:"date"`
	Planned       Stamp         `json:"planned"`
	Amount        Minor         `json:"amount"`
	Cap           Minor         `json:"cap"`
	MandateEnd    Date          `json:"mandateEnd"`
	Status        string        `json:"status"`
	StatusText    string        `json:"statusText"`
	Tone          string        `json:"tone"`
	Collected     Minor         `json:"collected"`
	Waived        Minor         `json:"waived"`
	Outstanding   Minor         `json:"outstanding"`
	Over          Minor         `json:"over"`
	Presentations int           `json:"presentations"`
	RetryLimit    Figure        `json:"retryLimit"`
	LastReason    string        `json:"lastReason"`
	Skipped       bool          `json:"skipped"`
	Flags         []Flag        `json:"flags"`
	Notice        NoticeView    `json:"notice"`
	Results       []ResultView  `json:"results"`
	Messages      []MessageView `json:"messages"`
	Next          Step          `json:"next"`
}

func (d *Due) flag(level, text, rule string) { d.Flags = append(d.Flags, Flag{level, text, rule}) }

func (d Due) blocked() bool {
	for _, f := range d.Flags {
		if f.Level == "block" {
			return true
		}
	}
	return false
}

// limitFor is the extra-authentication limit for a mandate's category.
func limitFor(r RailRules, c Category) Figure {
	if c == HighLimit {
		return r.LimitHigh
	}
	return r.LimitStandard
}

// noticeRule says whether a notice is needed on this mandate, and why not.
func noticeRule(r RailRules, c Category) (required bool, exempt string) {
	if r.RBIFramework && c == TransitTopUp {
		return false, "Automatic FASTag / NCMC top-up: the RBI framework needs no pre-debit notice."
	}
	return r.NoticeHours.Set, ""
}

// DueOf works out one debit as of now.
func (b *Book) DueOf(s *State, m *Mandate, date Date, now Stamp) (Due, error) {
	rules, err := Rules(m.Data.Rail, b.Settings.Rules)
	if err != nil {
		return Due{}, err
	}
	t := m.TermsOn(date)
	key := DueKey{m.ID, date}
	d := Due{Mandate: m.ID, Ref: m.Data.Ref, Customer: m.Data.Customer, Rail: m.Data.Rail, RailLabel: rules.Label,
		Currency: m.Currency, Date: date, Planned: date.At(t.DebitTime), Amount: t.Amount, Cap: t.Cap, MandateEnd: t.End,
		RetryLimit: rules.Retries, Flags: []Flag{}, Results: []ResultView{}, Messages: []MessageView{}, Next: Step{Offer: []string{}}}

	var last *ResultView
	var firstPresented Stamp
	for _, e := range s.Results[key] {
		r := e.Result
		v := ResultView{Seq: e.Seq, Outcome: r.Outcome, Reason: r.Reason, ReasonLabel: ReasonLabel(r.Reason), Amount: r.Amount, At: r.At, GatewayRef: r.GatewayRef, CapThen: r.CapThen}
		d.Results = append(d.Results, v)
		switch r.Outcome {
		case Success:
			d.Collected += r.Amount
		case PaidOutside:
			d.Collected += r.Amount
		case Returned:
			d.Collected -= r.Amount
		case Waived:
			d.Waived += r.Amount
		}
		if r.Outcome == Success || r.Outcome == Failed {
			d.Presentations++
			if firstPresented.Zero() {
				firstPresented = r.At
			}
		}
		if r.Outcome != Waived {
			vv := v
			last = &vv
		}
		if r.Outcome == Failed || r.Outcome == Returned {
			d.LastReason = r.Reason
		}
	}
	if d.Collected < 0 {
		// A return with no success under it (one missing, or on the wrong debit) is not a debt of twice the amount.
		d.flag("warn", "More is recorded as returned than as collected on this debit: a success is missing, or a return is on the wrong debit. It is counted as nothing collected.", "")
		d.Collected = 0
	}
	_, d.Skipped = s.Skips[key]
	d.Outstanding = max(0, d.Amount-d.Collected-d.Waived)
	d.Over = max(0, d.Collected-d.Amount)

	// the notice: what it must carry, whether it went out, and when
	required, exempt := noticeRule(rules, m.Data.Category)
	d.Notice = NoticeView{Required: required, RuleSet: rules.NoticeHours.Set, Hours: int(rules.NoticeHours.Value), Exempt: exempt,
		Merchant: b.Settings.Merchant, Amount: Format(d.Amount, m.Currency), When: d.Planned.Pretty(), Ref: m.Data.Ref, Reason: m.Data.Purpose}
	for _, n := range s.Notices[key] {
		if d.Notice.SentAt.Zero() || n.At.Before(d.Notice.SentAt) {
			d.Notice.SentAt, d.Notice.SentSeq, d.Notice.Via = n.At, n.Seq, n.Via
		}
	}
	if required {
		d.Notice.Deadline = d.Planned.AddHours(-d.Notice.Hours)
	}

	for _, e := range s.Messages[key] {
		mv := MessageView{Seq: e.Seq, Purpose: e.Message.Purpose, Amount: e.Message.Amount, Text: e.Message.Text, WhatsApp: e.Message.WhatsApp,
			SMS: e.Message.SMS, PayLink: e.Message.PayLink, Prepared: Wall(e.Recorded)}
		if sent, ok := s.Sent[e.Seq]; ok {
			mv.Sent = sent.At
		}
		d.Messages = append(d.Messages, mv)
	}

	open := d.Outstanding > 0
	if open {
		b.flags(&d, m, rules, now, firstPresented)
		if d.Presentations == 0 {
			if why, when, ok := deadBefore(s, m, date); ok {
				d.flag("block", fmt.Sprintf("An earlier debit on this mandate failed on %s with %q: later debits will fail too. Ask for a new mandate, or record the cancellation.", when.Pretty(), ReasonLabel(why)), "")
			}
		}
	}
	if d.Over > 0 {
		d.flag("warn", fmt.Sprintf("Collected %s more than the %s due: check for a double debit and refund the customer.", Format(d.Over, m.Currency), Format(d.Amount, m.Currency)), "")
	}
	if d.Skipped && d.Collected > 0 && len(d.Results) > 0 {
		d.flag("warn", "The customer opted out of this debit, yet money was recorded against it: check that the skip was honoured.", rbiSkipRule)
	}

	switch {
	case !open && d.Waived > 0 && d.Collected < d.Amount:
		d.Status, d.Tone = "waived", "grey"
		d.StatusText = fmt.Sprintf("Closed: %s collected, %s waived by you", Format(d.Collected, m.Currency), Format(d.Waived, m.Currency))
	case !open:
		d.Status, d.Tone, d.StatusText = "collected", "green", "Collected "+Format(d.Collected, m.Currency)
	case d.Skipped && d.Presentations == 0:
		d.Status, d.Tone, d.StatusText = "skipped", "amber", "Customer opted out of this debit: "+Format(d.Outstanding, m.Currency)+" not collected"
	case len(d.Results) > 0 && last != nil:
		switch {
		case last.Outcome == Returned:
			d.Status, d.StatusText = "returned", "Returned after debit ("+ReasonLabel(last.Reason)+"): "+Format(d.Outstanding, m.Currency)+" not collected"
		case last.Outcome == Failed:
			d.Status, d.StatusText = "failed", "Failed ("+ReasonLabel(last.Reason)+"): "+Format(d.Outstanding, m.Currency)+" not collected"
		default:
			d.Status, d.StatusText = "part", "Part collected: "+Format(d.Outstanding, m.Currency)+" still due"
		}
		d.Tone = "red"
	case m.Cancelled(d.Date) && !now.Before(d.Planned):
		d.Status, d.Tone = "cancelled", "red"
		d.StatusText = "Mandate cancelled, so this debit could not run: " + Format(d.Outstanding, m.Currency) + " not collected"
	case !now.Before(d.Planned):
		d.Status, d.Tone = "no_result", "red"
		d.StatusText = "No result recorded: NOT counted as collected. Check your gateway or bank report."
	case d.blocked():
		d.Status, d.Tone, d.StatusText = "blocked", "red", "Will not run as planned"
	default:
		d.Status, d.Tone, d.StatusText = "upcoming", "grey", "Planned"
	}
	b.next(s, &d, m, rules, now)
	return d, nil
}

const rbiSkipRule = "RBI E-mandate Framework, 2026: the customer may opt out of a single debit"

// flags are the reasons a debit that is still owed cannot, or may not, run.
func (b *Book) flags(d *Due, m *Mandate, rules RailRules, now Stamp, firstPresented Stamp) {
	cur := m.Currency
	if m.Cancelled(d.Date) {
		d.flag("block", fmt.Sprintf("The mandate was cancelled by the %s from %s: no debit can run on it.", m.CancelBy, m.CancelFrom.Pretty()), "")
		return // cap, limit, peak and notice checks mean nothing for a debit that cannot run
	}
	if d.Amount > d.Cap {
		d.flag("block", fmt.Sprintf("%s due is above the mandate's cap of %s: the bank will decline it. Amend the mandate with the customer.", Format(d.Amount, cur), Format(d.Cap, cur)), "")
	}
	lim := limitFor(rules, m.Data.Category)
	if lim.Set && d.Amount > Minor(lim.Value) {
		d.flag("block", fmt.Sprintf("%s is above %s: this debit needs the customer's extra authentication and will not run automatically.", Format(d.Amount, cur), Format(Minor(lim.Value), cur)), lim.Basis+": "+lim.Source)
	}
	if rules.RBIFramework && d.Date == m.Data.Start {
		d.flag("info", "First debit of the mandate: the customer approves it with extra authentication.", rbiSource)
	}
	if w, in := InPeak(d.Planned.Minutes(), rules.Peak); in {
		d.flag("block", fmt.Sprintf("Planned at %s, inside the hours %s when %s does not run debits. Amend the mandate's debit time.", Clock(d.Planned.Minutes()), Clock(w.From)+"-"+Clock(w.To), rules.Label), rules.PeakBasis+": "+rules.PeakSource)
	}
	if b.Settings.Merchant == "" {
		d.flag("warn", "Your business name is not set (Settings): a pre-debit notice must name the merchant.", "")
	}
	if m.Data.Purpose == "" {
		d.flag("warn", "This mandate has no purpose recorded: a pre-debit notice must give the reason for the debit.", "")
	}
	n := d.Notice
	if n.Exempt != "" {
		return
	}
	if !n.RuleSet {
		d.flag("warn", fmt.Sprintf("No pre-debit notice rule is set for %s. Check your provider's rules and set it under Settings.", rules.Label), "")
		return
	}
	if d.Presentations > 0 {
		if n.SentAt.Zero() || firstPresented.Before(n.SentAt.AddHours(n.Hours)) {
			d.flag("warn", fmt.Sprintf("The first attempt ran at %s without a notice recorded at least %d hours before it.", firstPresented.Pretty(), n.Hours), rules.NoticeHours.Basis+": "+rules.NoticeHours.Source)
		}
		return
	}
	switch {
	case !n.SentAt.Zero() && d.Planned.Before(n.SentAt.AddHours(n.Hours)):
		d.flag("block", fmt.Sprintf("The notice went out at %s, less than %d hours before the planned debit. Earliest debit: %s.", n.SentAt.Pretty(), n.Hours, n.SentAt.AddHours(n.Hours).Pretty()), rules.NoticeHours.Basis+": "+rules.NoticeHours.Source)
	case n.SentAt.Zero() && now.After(n.Deadline) && now.Before(d.Planned):
		d.flag("block", fmt.Sprintf("No notice recorded and the deadline (%s) has passed. If the notice goes out now, the earliest debit is %s.", n.Deadline.Pretty(), now.AddHours(n.Hours).Pretty()), rules.NoticeHours.Basis+": "+rules.NoticeHours.Source)
	case n.SentAt.Zero() && !now.Before(d.Planned):
		d.flag("warn", fmt.Sprintf("No pre-debit notice was recorded for this debit (it was due by %s).", n.Deadline.Pretty()), rules.NoticeHours.Basis+": "+rules.NoticeHours.Source)
	}
}

// next is the dunning ladder: what to do about a debit now.
func (b *Book) next(s *State, d *Due, m *Mandate, rules RailRules, now Stamp) {
	st := &d.Next
	offer := func(o ...string) { st.Offer = append(st.Offer, o...) }
	switch d.Status {
	case "collected", "waived":
		st.Action, st.Text = "none", "Nothing to do."
		return
	case "upcoming":
		if d.Notice.Required && d.Notice.SentAt.Zero() {
			st.Action, st.When = "notice", d.Notice.Deadline
			st.Text = "Make sure the pre-debit notice goes out by " + d.Notice.Deadline.Pretty() + ", then record when it went."
		} else {
			st.Action, st.Text = "none", "Planned for "+d.Planned.Pretty()+"."
		}
		return
	case "blocked":
		st.Action, st.Text = "fix", "Fix before it is due: "+firstBlock(d)
		if _, _, dead := deadBefore(s, m, d.Date); m.Cancelled(d.Date) || d.Amount > d.Cap || dead {
			offer("remandate")
		}
		return
	case "no_result":
		st.Action, st.Text = "record_result", "Find this debit in your gateway or bank report and record what happened. Until then it counts as not collected."
		return
	case "cancelled":
		st.Action = "remandate"
		st.Text = "No result will come: the mandate was cancelled. If " + Format(d.Outstanding, d.Currency) + " is still owed, ask for a new mandate and send a pay link; otherwise waive it."
		offer("remandate", "paylink")
		b.messageState(d)
		return
	case "skipped":
		st.Action, st.Text = "paylink", "The customer skipped this debit. If the amount is still owed, send a pay link; otherwise waive it."
		offer("paylink")
		b.messageState(d)
		return
	}
	// failed, returned or part collected
	dead := m.Cancelled(now.Date()) || (d.LastReason != "" && !Retryable(d.LastReason))
	switch {
	case dead:
		st.Action = "remandate"
		st.Text = "Retrying cannot help"
		if d.LastReason != "" && !Retryable(d.LastReason) {
			st.Text += " (" + ReasonLabel(d.LastReason) + ")"
		}
		st.Text += ". Ask the customer for a new mandate, and send a pay link for " + Format(d.Outstanding, d.Currency) + "."
		offer("remandate", "paylink")
	case !d.RetryLimit.Set:
		st.Action = "paylink"
		st.Text = "No retry limit is set for " + rules.Label + " (Settings), so no retry is planned. Send a pay link for " + Format(d.Outstanding, d.Currency) + ", or set the limit from your provider's rules."
		offer("paylink")
	case d.Presentations-1 >= int(d.RetryLimit.Value):
		st.Action = "paylink"
		st.Text = fmt.Sprintf("Retries used up (%d of %d). Send a pay link for %s.", d.Presentations-1, d.RetryLimit.Value, Format(d.Outstanding, d.Currency))
		offer("paylink")
	default:
		when, ok := b.retryAt(d, m, rules, now)
		if !ok {
			st.Action = "remandate"
			st.Text = "No retry fits before the mandate ends or is cancelled. Ask for a new mandate, and send a pay link for " + Format(d.Outstanding, d.Currency) + "."
			offer("remandate", "paylink")
			break
		}
		st.Action, st.When = "retry", when
		st.Text = fmt.Sprintf("Retry %d of %d: present %s again on %s (outside the rail's peak hours).", d.Presentations, d.RetryLimit.Value, Format(d.Outstanding, d.Currency), when.Pretty())
		if d.Notice.Required {
			st.Text += fmt.Sprintf(" This tool plans it at least %d hours after now so a fresh notice can go out first; confirm with your gateway whether a retry needs one.", d.Notice.Hours)
		}
		offer("paylink")
	}
	b.messageState(d)
}

// mandateDead is a reason that means the mandate itself no longer works.
func mandateDead(reason string) bool {
	return reason == "mandate_revoked" || reason == "mandate_expired" || reason == "account_closed" || reason == "invalid_mandate"
}

// deadBefore finds the latest failure on an earlier debit of the mandate whose
// reason means the mandate no longer works, unless a later debit succeeded.
func deadBefore(s *State, m *Mandate, date Date) (string, Stamp, bool) {
	var why string
	var when, lastOK Stamp
	for key, list := range s.Results {
		if key.Mandate != m.ID || !key.Due.Before(date) {
			continue
		}
		for _, e := range list {
			r := e.Result
			if (r.Outcome == Failed || r.Outcome == Returned) && mandateDead(r.Reason) && r.At.After(when) {
				why, when = r.Reason, r.At
			}
			if r.Outcome == Success && r.At.After(lastOK) {
				lastOK = r.At
			}
		}
	}
	return why, when, why != "" && !lastOK.After(when)
}

func firstBlock(d *Due) string {
	for _, f := range d.Flags {
		if f.Level == "block" {
			return f.Text
		}
	}
	return ""
}

// messageState adds what has happened to prepared messages to the step.
func (b *Book) messageState(d *Due) {
	for i := len(d.Messages) - 1; i >= 0; i-- {
		mv := d.Messages[i]
		what := "pay link"
		if mv.Purpose == "remandate" {
			what = "new-mandate request"
		}
		if mv.Sent.Zero() {
			d.Next.Text += fmt.Sprintf(" A %s was prepared on %s but is NOT marked sent.", what, mv.Prepared.Pretty())
		} else {
			d.Next.Text += fmt.Sprintf(" You marked the %s sent on %s; record the payment when it arrives.", what, mv.Sent.Pretty())
		}
		return
	}
}

// retryAt is the earliest retry: the retry gap after the last attempt, at the
// mandate's debit time, outside peak hours, after a notice could go out, and
// while the mandate is still valid and not cancelled.
func (b *Book) retryAt(d *Due, m *Mandate, rules RailRules, now Stamp) (Stamp, bool) {
	last := d.Results[len(d.Results)-1].At
	day := last.Date().AddDays(b.Settings.RetryGap)
	if day.Before(now.Date()) {
		day = now.Date()
	}
	for i := 0; i < 400; i++ {
		t := m.TermsOn(day)
		if day.After(t.End) || m.Cancelled(day) {
			return Stamp{}, false
		}
		at := day.At(t.DebitTime)
		_, peak := InPeak(at.Minutes(), rules.Peak)
		earliest := now
		if d.Notice.Required {
			earliest = now.AddHours(d.Notice.Hours)
		}
		if !peak && at.After(now) && !at.Before(earliest) {
			return at, true
		}
		day = day.AddDays(1)
	}
	return Stamp{}, false
}

// Calendar lists every expected debit with a date in [from, to].
func (b *Book) Calendar(from, to Date, now time.Time) ([]Due, error) {
	if to.Before(from) {
		return nil, fmt.Errorf("the range ends on %s, before it starts on %s", to, from)
	}
	s := b.Replay()
	wall := Wall(now)
	out := []Due{}
	for _, id := range s.Order {
		m := s.Mandates[id]
		for _, date := range m.DueDates(from, to) {
			d, err := b.DueOf(s, m, date, wall)
			if err != nil {
				return nil, err
			}
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Planned != out[j].Planned {
			return out[i].Planned.Before(out[j].Planned)
		}
		return normal(out[i].Customer) < normal(out[j].Customer)
	})
	return out, nil
}

// FindDue is one debit, for preparing a message about it.
func (b *Book) FindDue(mandate string, date Date, now time.Time) (*Mandate, Due, error) {
	s := b.Replay()
	m := s.Mandates[mandate]
	if m == nil {
		return nil, Due{}, fmt.Errorf("no mandate %q on the register", mandate)
	}
	if !m.IsDue(date) {
		return nil, Due{}, fmt.Errorf("%s is not a debit date of mandate %s", date, m.Data.Ref)
	}
	d, err := b.DueOf(s, m, date, Wall(now))
	return m, d, err
}
