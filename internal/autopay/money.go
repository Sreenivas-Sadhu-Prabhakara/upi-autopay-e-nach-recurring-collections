// Package autopay keeps a register of recurring-payment mandates (UPI AutoPay,
// e-NACH, card and wallet e-mandates in India; GCash, Maya and bank auto-debit
// in the Philippines), lays out the debit calendar they imply, reconciles what
// was actually collected against what was due, and works out the next dunning
// step when a debit fails.
//
// Everything is derived by replaying an append-only log of entries. Money is
// held in integer minor units — paise or centavos — and is never a float.
package autopay

import (
	"fmt"
	"strings"
)

// Minor is an amount in the currency's minor unit: paise or centavos.
type Minor int64

// Currency is the ISO 4217 code of a mandate's money.
type Currency string

const (
	INR Currency = "INR"
	PHP Currency = "PHP"
)

func (c Currency) symbol() string {
	if c == PHP {
		return "₱"
	}
	return "₹"
}

// Format prints an amount as the owner reads it: rupees in lakh grouping
// (₹1,23,456.50), pesos in thousands (₱123,456.50).
func Format(amount Minor, c Currency) string {
	sign := ""
	if amount < 0 {
		sign, amount = "-", -amount
	}
	return sign + c.symbol() + group(fmt.Sprintf("%d", int64(amount)/100), c == INR) + fmt.Sprintf(".%02d", int64(amount)%100)
}

// Plain is the amount as a link or a CSV takes it: 1234.50, no grouping.
func (m Minor) Plain() string {
	sign := ""
	if m < 0 {
		sign, m = "-", -m
	}
	return fmt.Sprintf("%s%d.%02d", sign, int64(m)/100, int64(m)%100)
}

func group(digits string, lakh bool) string {
	if len(digits) <= 3 {
		return digits
	}
	head, tail := digits[:len(digits)-3], digits[len(digits)-3:]
	step := 3
	if lakh {
		step = 2
	}
	var parts []string
	for len(head) > step {
		parts = append([]string{head[len(head)-step:]}, parts...)
		head = head[:len(head)-step]
	}
	return strings.Join(append([]string{head}, parts...), ",") + "," + tail
}

// ParseAmount reads a positive amount as typed: "1500", "1,500.50",
// "1,00,000", "₹ 15,000", "PHP 2,500". A comma is accepted only as a
// well-formed separator — international (1,000,000) or Indian (10,00,000)
// grouping — so "1,5", "80,50" and "1,00,00" are refused rather than read as
// 15, 8050 or 10000. More than two decimal places are refused, never rounded.
func ParseAmount(raw string) (Minor, error) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	for _, prefix := range []string{"inr", "php", "rs.", "rs", "₹", "₱"} {
		if strings.HasPrefix(lower, prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	s = strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), "\u00a0", "")
	if s == "" {
		return 0, fmt.Errorf("no amount was typed")
	}
	whole, frac, hasDot := strings.Cut(s, ".")
	if strings.Contains(frac, ",") || strings.Contains(frac, ".") {
		return 0, fmt.Errorf("%q is not an amount: type it like 1500.50", raw)
	}
	if strings.Contains(whole, ",") {
		groups := strings.Split(whole, ",")
		if !groupedInternational(groups) && !groupedIndian(groups) {
			return 0, fmt.Errorf("%q: that comma is not a thousands separator (write 1,500 or 1,00,000; a decimal point is a dot)", raw)
		}
		whole = strings.Join(groups, "")
	}
	if whole == "" {
		whole = "0"
	}
	if hasDot {
		frac = strings.TrimRight(frac, "0")
		if len(frac) > 2 {
			return 0, fmt.Errorf("%q has more than two decimal places; amounts are kept in exact paise or centavos and are not rounded", raw)
		}
	}
	for len(frac) < 2 {
		frac += "0"
	}
	if len(whole) > 13 {
		return 0, fmt.Errorf("%q is too large to be a recurring debit", raw)
	}
	var value int64
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("%q is not an amount: digits, one dot and grouping commas only", raw)
		}
		value = value*10 + int64(r-'0')
	}
	if value <= 0 {
		return 0, fmt.Errorf("%q: the amount must be more than zero", raw)
	}
	return Minor(value), nil
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// groupedInternational: 1 to 3 digits, then groups of exactly 3.
func groupedInternational(groups []string) bool {
	if len(groups[0]) < 1 || len(groups[0]) > 3 || !allDigits(groups[0]) {
		return false
	}
	for _, g := range groups[1:] {
		if len(g) != 3 || !allDigits(g) {
			return false
		}
	}
	return true
}

// groupedIndian: the last group 3 digits, every group before it 2, the first 1 or 2.
func groupedIndian(groups []string) bool {
	n := len(groups)
	if len(groups[n-1]) != 3 || !allDigits(groups[n-1]) {
		return false
	}
	if len(groups[0]) < 1 || len(groups[0]) > 2 || !allDigits(groups[0]) {
		return false
	}
	for _, g := range groups[1 : n-1] {
		if len(g) != 2 || !allDigits(g) {
			return false
		}
	}
	return true
}
