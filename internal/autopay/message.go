package autopay

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// This tool sends nothing. It prepares a message and the links that open the
// owner's own WhatsApp or SMS app with it typed in; the owner presses send and
// then marks it sent here.

var upiIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{2,256}@[A-Za-z][A-Za-z0-9.-]{1,63}$`)

// ValidUPIID refuses what is plainly not a UPI ID (name@handle).
func ValidUPIID(id string) error {
	if !upiIDPattern.MatchString(id) {
		return fmt.Errorf("%q does not look like a UPI ID: it reads like yourname@bankhandle", id)
	}
	return nil
}

// NormaliseMobile turns a typed mobile number into the international digits
// wa.me and sms: take: 91 and ten digits starting 6-9 for India, 63 and ten
// digits starting 9 for the Philippines.
func NormaliseMobile(raw string, c Currency) (string, error) {
	var digits strings.Builder
	for _, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case strings.ContainsRune(" +-()", r):
		default:
			return "", fmt.Errorf("%q is not a mobile number", raw)
		}
	}
	n := digits.String()
	if n == "" {
		return "", nil
	}
	cc := "91"
	if c == PHP {
		cc = "63"
	}
	switch {
	case len(n) == 12 && strings.HasPrefix(n, cc):
		n = n[2:]
	case len(n) == 11 && strings.HasPrefix(n, "0"):
		n = n[1:]
	}
	if c == PHP {
		if len(n) != 10 || n[0] != '9' {
			return "", fmt.Errorf("%q is not a Philippine mobile number: 09XX XXX XXXX or +63 9XX XXX XXXX", raw)
		}
	} else if len(n) != 10 || n[0] < '6' {
		return "", fmt.Errorf("%q is not an Indian mobile number: ten digits starting 6, 7, 8 or 9", raw)
	}
	return cc + n, nil
}

// escape percent-encodes for a link an app opens; a space becomes %20, not "+".
func escape(text string) string { return strings.ReplaceAll(url.QueryEscape(text), "+", "%20") }

// UPILink is the NPCI UPI deep link for a payee:
// upi://pay?pa=<UPI ID>&pn=<payee>&am=<amount>&cu=INR&tn=<note>.
// Merchant-only parameters (mc, tr, sign) are left out on purpose.
func UPILink(upiID, payee string, amount Minor, note string) string {
	link := "upi://pay?pa=" + upiID
	if payee != "" {
		link += "&pn=" + escape(payee)
	}
	link += "&am=" + amount.Plain() + "&cu=INR"
	if note != "" {
		link += "&tn=" + escape(note)
	}
	return link
}

// WhatsAppLink opens the owner's WhatsApp on that chat with the text typed in, unsent.
func WhatsAppLink(mobile, text string) string {
	if mobile == "" {
		return ""
	}
	return "https://wa.me/" + mobile + "?text=" + escape(text)
}

// SMSLink opens the phone's messaging app with number and body filled in, unsent (RFC 5724).
func SMSLink(mobile, text string) string {
	if mobile == "" {
		return ""
	}
	return "sms:+" + mobile + "?body=" + escape(text)
}

// Compose prepares a pay-link or re-mandate message for one debit.
func Compose(purpose string, m *Mandate, d Due, st Settings) (Message, error) {
	merchant := strings.TrimSpace(st.Merchant)
	if merchant == "" {
		return Message{}, fmt.Errorf("type your business name under Settings first: the customer needs to know who is asking")
	}
	label := m.Data.Purpose
	if label == "" {
		label = "your payment"
	}
	msg := Message{Purpose: purpose}
	switch purpose {
	case "paylink":
		if d.Outstanding <= 0 {
			return Message{}, fmt.Errorf("nothing is outstanding on this debit, so there is nothing to ask for")
		}
		msg.Amount = d.Outstanding
		amount := Format(d.Outstanding, m.Currency)
		if m.Currency == INR {
			upi := strings.TrimSpace(st.UPIID)
			if err := ValidUPIID(upi); err != nil {
				return Message{}, fmt.Errorf("set your UPI ID under Settings to make a pay link: %w", err)
			}
			msg.PayLink = UPILink(upi, merchant, d.Outstanding, "Mandate "+m.Data.Ref+" due "+d.Date.String())
			msg.Text = fmt.Sprintf("Dear %s, the %s debit of %s due on %s (mandate %s) was not collected. You can pay it now with this UPI link: %s . Please ignore this if you have already paid. - %s",
				m.Data.Customer, label, amount, d.Date.Pretty(), m.Data.Ref, msg.PayLink, merchant)
		} else {
			link := strings.TrimSpace(st.PHPayLink)
			if !strings.HasPrefix(link, "https://") {
				return Message{}, fmt.Errorf("paste your own payment link (starting https://) under Settings to make a pay link for a peso mandate")
			}
			msg.PayLink = link
			msg.Text = fmt.Sprintf("Dear %s, the %s debit of %s due on %s (mandate %s) was not collected. You can pay %s now here: %s . Please ignore this if you have already paid. - %s",
				m.Data.Customer, label, amount, d.Date.Pretty(), m.Data.Ref, amount, link, merchant)
		}
	case "remandate":
		link := strings.TrimSpace(st.MandateLinkIN)
		if m.Currency == PHP {
			link = strings.TrimSpace(st.MandateLinkPH)
		}
		why := "can no longer be used"
		switch {
		case !m.CancelFrom.Zero():
			why = "was cancelled from " + m.CancelFrom.Pretty()
		case d.LastReason != "":
			why = "could not be debited (" + strings.ToLower(ReasonLabel(d.LastReason)) + ")"
		case !d.MandateEnd.Zero():
			why = "ends on " + d.MandateEnd.Pretty()
		}
		ask := "Please reply and we will send you the link to set up a new one."
		if link != "" {
			ask = "Please set up a new one here: " + link
		}
		msg.Text = fmt.Sprintf("Dear %s, your auto-pay mandate %s for %s %s. %s - %s", m.Data.Customer, m.Data.Ref, label, why, ask, merchant)
	default:
		return Message{}, fmt.Errorf("%q is not a message this tool prepares", purpose)
	}
	if phone, err := NormaliseMobile(m.Data.Phone, m.Currency); err == nil && phone != "" {
		msg.WhatsApp, msg.SMS = WhatsAppLink(phone, msg.Text), SMSLink(phone, msg.Text)
	}
	return msg, nil
}
