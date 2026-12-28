package autopay

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// This file is the ONE place every rail rule lives: the pre-debit notice, the
// limit above which a debit needs the customer's extra authentication, the
// retry limit and the hours a rail will not run debits. Each figure carries its
// source and the date it was checked. A figure with no source is left NOT SET:
// the tool then refuses to plan whatever depends on it and says so, rather than
// guessing. The owner may set or override any figure under Settings.

// Rail is how a mandate collects.
type Rail string

const (
	UPIAutoPay    Rail = "upi_autopay"
	CardMandate   Rail = "card"
	WalletMandate Rail = "ppi_wallet"
	ENACH         Rail = "enach"
	GCashAutoPay  Rail = "gcash_autopay"
	MayaAutoPay   Rail = "maya_autopay"
	PHBankDebit   Rail = "ph_direct_debit"
)

// Category matters only on the rails the RBI e-mandate framework covers.
type Category string

const (
	Standard     Category = "standard"
	HighLimit    Category = "high_limit"    // insurance premium, mutual fund subscription, credit card bill
	TransitTopUp Category = "transit_topup" // automatic FASTag or NCMC top-up
)

const (
	rbiSource   = "RBI Digital Payments - E-mandate Framework, 2026 (RBI/DPSS/2026-27/396, 21 April 2026), https://www.rbi.org.in/scripts/NotificationUser.aspx?Id=13374"
	npciSource  = "NPCI UPI AutoPay operating limits from 1 August 2025, as reported (NPCI circular not opened): https://upstox.com/news/personal-finance/latest-updates/balance-checks-to-autopay-mandates-these-upi-transactions-will-face-restrictions-from-august-1/article-170413 and https://www.cashfree.com/docs/payments/subscription/upi-autopay.md"
	lawChecked  = "checked 22 Dec 2026"
	basisRBI    = "RBI circular"
	basisReport = "secondary source"
	basisOwner  = "set by you"
	basisUnset  = "not set"
)

type railInfo struct {
	rail     Rail
	label    string
	currency Currency
	rbi      bool // covered by the RBI e-mandate framework
	note     string
}

var rails = []railInfo{
	{UPIAutoPay, "UPI AutoPay", INR, true, ""},
	{CardMandate, "Card e-mandate", INR, true, ""},
	{WalletMandate, "Prepaid wallet e-mandate", INR, true, ""},
	{ENACH, "e-NACH / NACH", INR, false, "The RBI e-mandate framework of 21 April 2026 does not mention NACH, so its limits and notice are not applied here. Set e-NACH figures from your sponsor bank's or NPCI's current rules."},
	{GCashAutoPay, "GCash AutoPay", PHP, false, "No BSP rule on AutoPay notice, retries or limits was found. Set them from your provider's terms."},
	{MayaAutoPay, "Maya AutoPay", PHP, false, "No BSP rule on AutoPay notice, retries or limits was found. Set them from your provider's terms."},
	{PHBankDebit, "PH bank auto-debit / Direct Debit PH", PHP, false, "Direct Debit PH (PPMI) says cancelling stops future debits only (https://www.philpayments.org.ph/directdebit, read 29 Dec 2026). Notice, retries and limits: set them from your bank's terms."},
}

func info(r Rail) (railInfo, bool) {
	for _, x := range rails {
		if x.rail == r {
			return x, true
		}
	}
	return railInfo{}, false
}

// Figure is one rule value with where it came from.
type Figure struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Unit   string `json:"unit"`
	Set    bool   `json:"set"`
	Value  int64  `json:"value"`
	Basis  string `json:"basis"`
	Source string `json:"source"`
}

// Window is a stretch of the day, in minutes after midnight, [From, To).
type Window struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// RailRules is every figure in force for one rail after the owner's settings.
type RailRules struct {
	Rail          Rail     `json:"rail"`
	Label         string   `json:"label"`
	Currency      Currency `json:"currency"`
	RBIFramework  bool     `json:"rbiFramework"`
	Note          string   `json:"note"`
	NoticeHours   Figure   `json:"noticeHours"`
	Retries       Figure   `json:"retries"`
	LimitStandard Figure   `json:"limitStandard"`
	LimitHigh     Figure   `json:"limitHigh"`
	Peak          []Window `json:"peak"`
	PeakText      string   `json:"peakText"`
	PeakBasis     string   `json:"peakBasis"`
	PeakSource    string   `json:"peakSource"`
}

func sourced(key, label, unit string, v int64, basis, source string) Figure {
	return Figure{Key: key, Label: label, Unit: unit, Set: true, Value: v, Basis: basis, Source: source + " (" + lawChecked + ")"}
}

func unset(key, label, unit string) Figure {
	return Figure{Key: key, Label: label, Unit: unit, Basis: basisUnset, Source: "No source found: check current rules with your bank or gateway and set it here."}
}

func defaults(x railInfo) RailRules {
	k := string(x.rail) + "."
	r := RailRules{Rail: x.rail, Label: x.label, Currency: x.currency, RBIFramework: x.rbi, Note: x.note, PeakBasis: basisUnset}
	r.NoticeHours = unset(k+"notice_hours", "Pre-debit notice, hours before the debit", "hours")
	r.Retries = unset(k+"retries", "Retries allowed after a failed debit", "retries")
	r.LimitStandard = unset(k+"limit_standard", "Most a debit may be without the customer's extra authentication", "minor")
	r.LimitHigh = unset(k+"limit_high", "Same, for insurance, mutual fund and credit card bill mandates", "minor")
	if x.rbi {
		r.NoticeHours = sourced(k+"notice_hours", r.NoticeHours.Label, "hours", 24, basisRBI, rbiSource)
		r.LimitStandard = sourced(k+"limit_standard", r.LimitStandard.Label, "minor", 15000_00, basisRBI, rbiSource)
		r.LimitHigh = sourced(k+"limit_high", r.LimitHigh.Label, "minor", 1_00_000_00, basisRBI, rbiSource)
	}
	if x.rail == UPIAutoPay {
		r.Retries = sourced(k+"retries", r.Retries.Label, "retries", 3, basisReport, npciSource)
		r.Peak = []Window{{10 * 60, 13 * 60}, {17 * 60, 21*60 + 30}}
		r.PeakBasis, r.PeakSource = basisReport, npciSource+" ("+lawChecked+")"
	}
	r.PeakText = PeakText(r.Peak)
	return r
}

// Rules returns the rules in force for a rail, with the owner's overrides
// (keys like "upi_autopay.retries" or "enach.notice_hours"; "<rail>.peak" takes
// "10:00-13:00,17:00-21:30" or "none") laid over the sourced defaults.
func Rules(r Rail, overrides map[string]string) (RailRules, error) {
	x, ok := info(r)
	if !ok {
		return RailRules{}, fmt.Errorf("%q is not a rail this tool knows", r)
	}
	out := defaults(x)
	for _, f := range []*Figure{&out.NoticeHours, &out.Retries, &out.LimitStandard, &out.LimitHigh} {
		raw := strings.TrimSpace(overrides[f.Key])
		if raw == "" {
			continue
		}
		v, err := parseFigure(*f, raw)
		if err != nil {
			return RailRules{}, err
		}
		f.Set, f.Value, f.Basis, f.Source = true, v, basisOwner, "Typed in Settings by you. Keep the source of your figure in your own records."
	}
	if raw := strings.TrimSpace(overrides[string(r)+".peak"]); raw != "" {
		peak, err := ParsePeak(raw)
		if err != nil {
			return RailRules{}, err
		}
		out.Peak, out.PeakText, out.PeakBasis, out.PeakSource = peak, PeakText(peak), basisOwner, "Typed in Settings by you."
	}
	return out, nil
}

// AllRules lists every rail's rules, in the order the rails are shown.
func AllRules(overrides map[string]string) ([]RailRules, error) {
	var out []RailRules
	for _, x := range rails {
		r, err := Rules(x.rail, overrides)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// ValidateOverrides refuses a setting the rules could not use, before it is saved.
func ValidateOverrides(overrides map[string]string) error {
	known := map[string]bool{}
	for _, x := range rails {
		d := defaults(x)
		for _, f := range []Figure{d.NoticeHours, d.Retries, d.LimitStandard, d.LimitHigh} {
			known[f.Key] = true
		}
		known[string(x.rail)+".peak"] = true
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !known[k] {
			return fmt.Errorf("%q is not a setting this tool has", k)
		}
	}
	_, err := AllRules(overrides)
	return err
}

func parseFigure(f Figure, raw string) (int64, error) {
	if f.Unit == "minor" {
		v, err := ParseAmount(raw)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", f.Label, err)
		}
		return int64(v), nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > 1000 {
		return 0, fmt.Errorf("%s: %q is not a whole number from 0 to 1000", f.Label, raw)
	}
	return int64(v), nil
}

// ParsePeak reads "10:00-13:00, 17:00-21:30" or "none".
func ParsePeak(raw string) ([]Window, error) {
	if strings.EqualFold(strings.TrimSpace(raw), "none") {
		return []Window{}, nil
	}
	var out []Window
	for _, part := range strings.Split(raw, ",") {
		from, to, ok := strings.Cut(strings.TrimSpace(part), "-")
		if !ok {
			return nil, fmt.Errorf("%q is not a window: write it like 10:00-13:00", part)
		}
		a, err := ParseClock(from)
		if err != nil {
			return nil, err
		}
		b, err := ParseClock(to)
		if err != nil {
			return nil, err
		}
		if b <= a {
			return nil, fmt.Errorf("%q ends before it starts", part)
		}
		out = append(out, Window{a, b})
	}
	return out, nil
}

// PeakText prints windows the way ParsePeak reads them.
func PeakText(w []Window) string {
	if len(w) == 0 {
		return "none"
	}
	parts := make([]string, len(w))
	for i, x := range w {
		parts[i] = Clock(x.From) + "-" + Clock(x.To)
	}
	return strings.Join(parts, ", ")
}

// InPeak reports the window a time of day falls in.
func InPeak(minutes int, peak []Window) (Window, bool) {
	for _, w := range peak {
		if minutes >= w.From && minutes < w.To {
			return w, true
		}
	}
	return Window{}, false
}

// RailLabels is every rail for the interface's picker.
func RailLabels() []map[string]string {
	var out []map[string]string
	for _, x := range rails {
		out = append(out, map[string]string{"rail": string(x.rail), "label": x.label, "currency": string(x.currency)})
	}
	return out
}
