package autopay

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Date is a calendar day with no clock and no zone, written YYYY-MM-DD.
type Date struct{ t time.Time }

// Stamp is a wall-clock minute on the business's own clock (IST or PHT), with
// no zone: "2026-12-30T07:00". Debits, notices and results are all stamped in
// it, so "at least 24 hours before" is plain arithmetic on one clock.
type Stamp struct{ t time.Time }

func NewDate(y int, m time.Month, d int) Date { return Date{time.Date(y, m, d, 0, 0, 0, 0, time.UTC)} }

func (d Date) Zero() bool              { return d.t.IsZero() }
func (d Date) String() string          { return d.t.Format("2006-01-02") }
func (d Date) Before(o Date) bool      { return d.t.Before(o.t) }
func (d Date) After(o Date) bool       { return d.t.After(o.t) }
func (d Date) AddDays(n int) Date      { return Date{d.t.AddDate(0, 0, n)} }
func (d Date) DaysUntil(o Date) int    { return int(o.t.Sub(d.t).Hours() / 24) }
func (d Date) At(minutes int) Stamp    { return Stamp{d.t.Add(time.Duration(minutes) * time.Minute)} }
func (d Date) Weekday() time.Weekday   { return d.t.Weekday() }
func (d Date) Pretty() string          { return d.t.Format("Mon 2 Jan 2006") }
func (s Stamp) Zero() bool             { return s.t.IsZero() }
func (s Stamp) String() string         { return s.t.Format("2006-01-02T15:04") }
func (s Stamp) Pretty() string         { return s.t.Format("Mon 2 Jan 2006, 15:04") }
func (s Stamp) Before(o Stamp) bool    { return s.t.Before(o.t) }
func (s Stamp) After(o Stamp) bool     { return s.t.After(o.t) }
func (s Stamp) Date() Date             { y, m, d := s.t.Date(); return NewDate(y, m, d) }
func (s Stamp) Minutes() int           { return s.t.Hour()*60 + s.t.Minute() }
func (s Stamp) AddHours(h int) Stamp   { return Stamp{s.t.Add(time.Duration(h) * time.Hour)} }
func (s Stamp) AddMinutes(m int) Stamp { return Stamp{s.t.Add(time.Duration(m) * time.Minute)} }

// AddMonths steps n months from an anchor day, keeping the anchor's day of the
// month and falling back to the month's last day when it is shorter: a
// mandate anchored on the 31st debits on 28 or 29 February, then the 31st of
// March again. It is always computed from the anchor, never from the last
// result, so the day never drifts.
func (d Date) AddMonths(n int) Date {
	y, m, day := d.t.Date()
	first := time.Date(y, m+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	if day > last {
		day = last
	}
	return NewDate(first.Year(), first.Month(), day)
}

// Wall turns a real instant into the wall-clock minute on the machine's own
// zone, which is the business's clock.
func Wall(t time.Time) Stamp {
	t = t.Local()
	return Stamp{time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)}
}

// ParseDate reads YYYY-MM-DD, and DD-MM-YYYY or DD/MM/YYYY as a gateway report
// may print it. Empty is the zero date.
func ParseDate(raw string) (Date, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Date{}, nil
	}
	for _, layout := range []string{"2006-01-02", "02-01-2006", "02/01/2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return Date{t}, nil
		}
	}
	return Date{}, fmt.Errorf("%q is not a date: use YYYY-MM-DD (or DD-MM-YYYY)", raw)
}

// ParseStamp reads "YYYY-MM-DDTHH:MM" or "YYYY-MM-DD HH:MM".
func ParseStamp(raw string) (Stamp, error) {
	s := strings.TrimSpace(strings.Replace(strings.TrimSpace(raw), " ", "T", 1))
	if s == "" {
		return Stamp{}, nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "02-01-2006T15:04", "02/01/2006T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return Stamp{t.Truncate(time.Minute)}, nil
		}
	}
	return Stamp{}, fmt.Errorf("%q is not a date and time: use YYYY-MM-DD HH:MM", raw)
}

// ParseClock reads "HH:MM" into minutes after midnight.
func ParseClock(raw string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("%q is not a time of day: use HH:MM, 24-hour", raw)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// Clock prints minutes after midnight as HH:MM.
func Clock(minutes int) string { return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60) }

func (d Date) MarshalJSON() ([]byte, error) {
	if d.Zero() {
		return []byte(`""`), nil
	}
	return json.Marshal(d.String())
}

func (d *Date) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	parsed, err := ParseDate(s)
	*d = parsed
	return err
}

func (s Stamp) MarshalJSON() ([]byte, error) {
	if s.Zero() {
		return []byte(`""`), nil
	}
	return json.Marshal(s.String())
}

func (s *Stamp) UnmarshalJSON(b []byte) error {
	var raw string
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	parsed, err := ParseStamp(raw)
	*s = parsed
	return err
}
