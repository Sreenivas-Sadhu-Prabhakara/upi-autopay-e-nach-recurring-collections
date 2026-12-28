package autopay

import (
	"strings"
	"testing"
)

// Mislead 6: a typed amount misread by a factor of ten or a hundred.
func TestParseAmountGroupings(t *testing.T) {
	good := map[string]Minor{
		"1500": 150000, "1,500": 150000, "1,500.50": 150050, "15,000": 1500000, "1,00,000": 10000000,
		"10,00,000.05": 100000005, "100,000": 10000000, "1,000,000": 100000000, "₹ 15,000": 1500000,
		"PHP 2,500.5": 250050, "Rs.999": 99900, "0.01": 1, ".5": 50, "12.500": 1250,
	}
	for in, want := range good {
		got, err := ParseAmount(in)
		if err != nil || got != want {
			t.Errorf("ParseAmount(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"1,5", "80,50", "1,00,00", "1,0000", "12,34,5678", "1.250,00", "1,000,00,000", "12.345", "", "-50", "0", "abc", "1,,000", ",500"} {
		if got, err := ParseAmount(in); err == nil {
			t.Errorf("ParseAmount(%q) = %d; want it refused", in, got)
		} else if in == "80,50" && !strings.Contains(err.Error(), "80,50") {
			t.Errorf("the refusal should say what was typed: %v", err)
		}
	}
}

func TestFormatGroupsByCurrency(t *testing.T) {
	if got := Format(12345650, INR); got != "₹1,23,456.50" {
		t.Errorf("INR = %s", got)
	}
	if got := Format(12345650, PHP); got != "₱123,456.50" {
		t.Errorf("PHP = %s", got)
	}
	if got := Minor(1500005).Plain(); got != "15000.05" {
		t.Errorf("Plain = %s", got)
	}
}

func TestMonthlyAnchorDoesNotDrift(t *testing.T) {
	start := NewDate(2027, 1, 31)
	want := []string{"2027-01-31", "2027-02-28", "2027-03-31", "2027-04-30"}
	for i, w := range want {
		if got := start.AddMonths(i).String(); got != w {
			t.Errorf("month %d = %s, want %s", i, got, w)
		}
	}
	if got := NewDate(2028, 2, 29).AddMonths(12).String(); got != "2029-02-28" {
		t.Errorf("leap day + 1 year = %s", got)
	}
}

func TestParseDatesAndClock(t *testing.T) {
	for _, in := range []string{"2026-12-05", "05-12-2026", "05/12/2026"} {
		d, err := ParseDate(in)
		if err != nil || d.String() != "2026-12-05" {
			t.Errorf("ParseDate(%q) = %s, %v", in, d, err)
		}
	}
	if _, err := ParseDate("12/31/2026"); err == nil {
		t.Error("a month-first date must be refused, not guessed")
	}
	s, err := ParseStamp("2026-12-05 07:30")
	if err != nil || s.String() != "2026-12-05T07:30" {
		t.Errorf("ParseStamp = %s, %v", s, err)
	}
	if _, err := ParseClock("25:00"); err == nil {
		t.Error("25:00 accepted")
	}
}

func TestRulesDefaultsAndUnset(t *testing.T) {
	upi, _ := Rules(UPIAutoPay, nil)
	if !upi.NoticeHours.Set || upi.NoticeHours.Value != 24 || upi.LimitStandard.Value != 1500000 || upi.LimitHigh.Value != 10000000 || upi.Retries.Value != 3 {
		t.Errorf("UPI defaults wrong: %+v", upi)
	}
	if upi.PeakText != "10:00-13:00, 17:00-21:30" || upi.Retries.Basis != basisReport {
		t.Errorf("UPI peak/basis wrong: %s %s", upi.PeakText, upi.Retries.Basis)
	}
	for _, r := range []Rail{ENACH, GCashAutoPay, MayaAutoPay, PHBankDebit} {
		x, _ := Rules(r, nil)
		if x.NoticeHours.Set || x.Retries.Set || x.LimitStandard.Set || len(x.Peak) != 0 {
			t.Errorf("%s must start with every figure NOT SET (no source), got %+v", r, x)
		}
	}
	card, _ := Rules(CardMandate, nil)
	if card.Retries.Set {
		t.Error("no source gives a card retry limit; it must be unset")
	}
	en, err := Rules(ENACH, map[string]string{"enach.retries": "2", "enach.peak": "none"})
	if err != nil || !en.Retries.Set || en.Retries.Value != 2 || en.Retries.Basis != basisOwner {
		t.Errorf("owner override not applied: %+v %v", en.Retries, err)
	}
	if err := ValidateOverrides(map[string]string{"enach.retry": "2"}); err == nil {
		t.Error("an unknown setting key must be refused")
	}
	if err := ValidateOverrides(map[string]string{"upi_autopay.limit_standard": "1,5"}); err == nil {
		t.Error("a misgrouped limit must be refused")
	}
	if _, err := ParsePeak("13:00-10:00"); err == nil {
		t.Error("a backwards window accepted")
	}
}

func TestMobileAndLinks(t *testing.T) {
	cases := map[string]string{"98765 43210": "919876543210", "+91-98765-43210": "919876543210", "09876543210": "919876543210"}
	for in, want := range cases {
		if got, err := NormaliseMobile(in, INR); err != nil || got != want {
			t.Errorf("IN %q = %s %v", in, got, err)
		}
	}
	if got, err := NormaliseMobile("0917 123 4567", PHP); err != nil || got != "639171234567" {
		t.Errorf("PH = %s %v", got, err)
	}
	if _, err := NormaliseMobile("12345", INR); err == nil {
		t.Error("short number accepted")
	}
	link := UPILink("shop@okbank", "Asha & Co", 150050, "Mandate X1")
	if link != "upi://pay?pa=shop@okbank&pn=Asha%20%26%20Co&am=1500.50&cu=INR&tn=Mandate%20X1" {
		t.Errorf("UPI link = %s", link)
	}
	if !strings.HasPrefix(WhatsAppLink("919876543210", "hi there"), "https://wa.me/919876543210?text=hi%20there") {
		t.Error("wa.me link wrong")
	}
	if SMSLink("", "x") != "" {
		t.Error("no number must give no link")
	}
}
