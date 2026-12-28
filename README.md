# UPI AutoPay / e-NACH Recurring-Collections Manager

A register of the recurring-payment mandates a small business collects through. It covers UPI AutoPay, card and wallet e-mandates and e-NACH in India, and GCash AutoPay, Maya AutoPay and bank auto-debit in the Philippines. From the register it builds the **debit calendar**, **reconciles** collected against due, and runs a **dunning ladder**: retry, fresh pay link, or a new mandate when a debit fails.

It is one Go binary with nothing outside the standard library. It serves a web interface on `127.0.0.1` and keeps everything in one local JSON file. It makes **no outbound network connection**. Part of **[Open MSME](https://sreenivas-sadhu-prabhakara.github.io/openmsme/)**, free open-source tools for micro and small businesses in India and the Philippines.

## What it does

- **Mandate register.** Each mandate records:
  - its reference (UMRN or mandate ID), customer, mobile and purpose;
  - its rail and category;
  - its frequency and first debit date;
  - the amount due each cycle, the mandate cap, the validity end and the planned debit time.

  A change the customer approved is an **amendment** effective from a date. A typing mistake is a **correction** that names the entry it replaces. A revocation or cancellation is its own entry. Two live mandates whose customer names match once case, spaces and punctuation are removed, or whose mobile numbers match, are flagged as a possible double debit. The same mandate reference typed differently is refused.
- **Debit calendar.** Dates follow from the first debit date and the frequency. They are computed from that anchor each time, so they never drift: the 31st becomes the last day of a shorter month. Nothing is planned after the validity ends. Each debit is flagged **will not run** when:
  - the mandate is cancelled;
  - the amount is above the cap;
  - the amount is above the extra-authentication limit (UPI, card and wallet only);
  - the planned time is inside UPI peak hours;
  - the pre-debit notice is late or missing;
  - an earlier debit failed with *revoked*, *expired*, *account closed* or *invalid mandate* and nothing has succeeded since.

  The notice's required content (merchant, amount, date and time, mandate reference, reason) is shown so you can check what your gateway sends.
- **Reconciliation.** For a date range, per currency (rupees and pesos are never added), it shows:
  - what was due so far and what was collected;
  - what was not collected, broken down into failed or part paid, returned, skipped by the customer, due on a cancelled mandate, and no result recorded;
  - waived amounts, over-collection, and upcoming debits.

  **A debit with no recorded result counts as not collected.** A return recorded with no success under it counts as nothing collected, not as a negative, and is flagged. The rows can be downloaded as a CSV or printed. Results are entered by hand or imported as a CSV in this tool's own layout: `mandate_ref,due_date,outcome,amount,debit_at,reason,gateway_ref`. The import is all or nothing: one bad row refuses the file and names its line. A row that repeats a recorded gateway reference is skipped.
- **Dunning ladder.** For every debit up to a week ahead that is not collected, it gives the next step:
  - **record the result** when nothing is recorded yet;
  - **retry** when the reason allows one and retries are left. The retry date is the retry gap after the last attempt, at the mandate's debit time, outside peak hours, at least the notice period after now, and inside the mandate's validity;
  - **send a pay link** when retries are used up or the rail's retry limit is not set;
  - **ask for a new mandate** when retrying cannot help, or when the debit fell after the mandate was cancelled (no result will come for it: send a pay link if the amount is still owed, or waive it).

  Messages are **prepared**: the text, a `upi://pay` link (or your own peso payment link), and `wa.me` and `sms:` links that open your phone. A message reads **NOT sent** until you press "I sent it".
- **Append-only log.** Nothing is edited or deleted. Voids and corrections are new entries, and the replaced entry stays visible, marked. Each entry carries the tool's own "recorded" time, separate from the dates you assert. Totals are replayed from the log every time and do not depend on the order entries were typed: a return recorded before its success gives the same answer. Each result stores the cap and expected amount in force when it was recorded. An amendment, cancellation, void or correction that would re-read debits already acted on lists those debits and asks you to confirm before it is saved. The log is **not** hash-chained, and the tool does not claim to detect tampering with the data file.

## Who it's for

MSMEs with recurring revenue: AMC contracts, subscriptions, EMIs, tuition, rent, SaaS. They collect through UPI AutoPay or e-NACH in India, or GCash/Maya AutoPay or bank auto-debit in the Philippines, and today track mandates and failures by hand.

## The named rules it implements

Every rail figure lives in one file, `internal/autopay/rules.go`, with its source. The Settings tab shows each figure's basis (*RBI circular*, *secondary source*, *set by you* or **not set**) beside it. A figure that is not set is never guessed: whatever depends on it is not planned, and the tool says so.

| Rule | Figure in the tool | Source (checked) |
| --- | --- | --- |
| RBI Digital Payments - E-mandate Framework, 2026 (RBI/DPSS/2026-27/396, 21 April 2026): recurring debit without extra authentication, card / prepaid wallet / UPI | up to ₹15,000 per debit; above that the debit is flagged as needing the customer's extra authentication | https://www.rbi.org.in/scripts/NotificationUser.aspx?Id=13374 (22 Dec 2026) |
| Same: insurance premium, mutual fund subscription, credit card bill | up to ₹1,00,000 per debit | same |
| Same: pre-debit notice | at least 24 hours before; content merchant, amount, date and time, reference, reason | same |
| Same: no notice for automatic FASTag / NCMC top-up | the "transit top-up" category needs no notice | same, via the second-agent correction of 22 Dec 2026 |
| Same: customer may opt out of a single debit | the "skipped" state | same |
| Same: first debit needs extra authentication | shown on the first debit of a UPI/card/wallet mandate | same |
| NPCI UPI AutoPay operating limits from 1 Aug 2025 | 1 attempt + 3 retries; no debits 10:00–13:00 and 17:00–21:30. Labelled **secondary source**: the NPCI circular was not opened | https://upstox.com/news/personal-finance/latest-updates/balance-checks-to-autopay-mandates-these-upi-transactions-will-face-restrictions-from-august-1/article-170413 and https://www.cashfree.com/docs/payments/subscription/upi-autopay.md (22 Dec 2026) |
| e-NACH / NACH | **not set**: the RBI framework does not mention NACH, so its limits and notice are not applied. Retries, notice and limits are yours to set | law check of 22 Dec 2026 |
| Philippine AutoPay / bank auto-debit | **not set**: no BSP rule on notice, retries or limits was found. Direct Debit PH (PPMI) says cancelling stops future debits only | https://www.philpayments.org.ph/directdebit (read 29 Dec 2026) |
| UPI deep link | `upi://pay?pa=…&pn=…&am=…&cu=INR&tn=…`, payee parameters only | NPCI UPI linking specification (deep-link form) |
| `wa.me` / `sms:` links | open your own app with the text typed in, unsent | WhatsApp click-to-chat; RFC 5724 |
| Expiry warning (30 days), retry gap (1 day) | **this tool's own defaults, not anybody's rule**; both editable | — |

## Install and run

```sh
# Go 1.25 or later
go build -o upi-autopay-e-nach-recurring-collections .
./upi-autopay-e-nach-recurring-collections            # http://127.0.0.1:8080/

# another port or data file
./upi-autopay-e-nach-recurring-collections -addr 127.0.0.1:8674 -data ~/autopay.json

# checks
gofmt -l . && go vet ./... && go test ./...
```

The data file (default `./upi-autopay-e-nach-recurring-collections-data.json`) holds customers' names, mobile numbers and mandate references. It is written with mode `0600`, so only your user account on that machine (and an administrator) can read it. Back it up by copying it. Nothing is logged to the console except the address and the file path, and exported filenames carry only dates. An empty or cut-off data file is refused at start-up rather than opened as a new, empty book. A save that fails leaves memory and disk as they were.

## Scope and accuracy

- **It sends and connects to nothing.** It does not present debits, send pre-debit notices, register mandates or deliver messages. Your gateway, bank or wallet does those, and you record here what they did. "Notice sent" is your record of their report.
- **It knows only what you record.** It cannot know a debit happened until you enter or import it, and until then the debit counts as not collected.
- **The results CSV is this tool's own layout**, not any gateway's or NPCI's format.
- **Limits change, and differ by gateway.** The UPI retry and peak-hour figures rest on secondary sources. Card and wallet retry limits, every e-NACH figure, and every Philippine figure are unset until you set them. Confirm with your gateway or bank.
- **A planned retry assumes** the retry needs a fresh pre-debit notice, which is the cautious reading. Confirm with your gateway.
- **It is not legal advice** and does not make anyone compliant. It prints no invoice or receipt, so it is not a BIR e-invoice and issues no withholding line. It does not track payment fees.
- **The pay-link amount is not checked** against any per-payment UPI ceiling.
- Related Open MSME tools: the WhatsApp Collections Sequencer for one-off unpaid invoices, the Invoice with Embedded UPI/GCash Pay Button, and the DSO & Receivables Aging Tracker.
