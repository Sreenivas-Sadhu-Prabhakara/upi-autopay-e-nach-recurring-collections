/* AutoPay Collections — the local interface.
 *
 * Every rule, every amount parse and every status lives in the Go package
 * behind /api. This file draws the answers and posts what the owner typed, as
 * typed. Everything is built with createElement and textContent, never
 * innerHTML: names and references are whatever the owner typed. */
(function () {
  "use strict";

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }
  function clear(n) { while (n.firstChild) n.removeChild(n.firstChild); }
  function byId(id) { return document.getElementById(id); }
  function flash(msg, level) {
    var b = byId("flash");
    b.textContent = msg || "";
    if (level) b.setAttribute("data-level", level); else b.removeAttribute("data-level");
    b.hidden = !msg;
    if (msg) b.scrollIntoView({ block: "nearest" });
  }
  function fail(err) { flash(err && err.message ? err.message : String(err), "bad"); }

  function api(method, path, body, raw) {
    var opt = { method: method, headers: {} };
    if (body !== undefined) {
      if (raw) { opt.headers["Content-Type"] = "text/csv"; opt.body = body; }
      else { opt.headers["Content-Type"] = "application/json"; opt.body = JSON.stringify(body); }
    }
    return fetch(path, opt).then(function (r) {
      return r.json().then(function (p) {
        if (r.status === 409 && p.impact) { var e = new Error(p.error); e.impact = p.impact; throw e; }
        if (!r.ok) throw new Error((p && p.error) || ("the tool returned " + r.status));
        return p;
      });
    });
  }

  /* display only: minor units (integers) to grouped text. No arithmetic here. */
  function money(minor, cur) {
    var neg = minor < 0; if (neg) minor = -minor;
    var whole = String(Math.floor(minor / 100)), frac = String(minor % 100).padStart(2, "0");
    var head = whole.slice(0, -3), tail = whole.slice(-3), step = cur === "PHP" ? 3 : 2, parts = [];
    while (head.length > step) { parts.unshift(head.slice(-step)); head = head.slice(0, -step); }
    if (head) parts.unshift(head);
    parts.push(tail);
    return (neg ? "-" : "") + (cur === "PHP" ? "₱" : "₹") + parts.join(",") + "." + frac;
  }
  function plain(minor) { return Math.floor(minor / 100) + "." + String(minor % 100).padStart(2, "0"); }
  function stampText(s) { return s ? s.replace("T", " ") : ""; }

  var state = null;
  var pending = null;        // a request waiting for "Confirm and save"
  var correctingMandate = 0; // seq of the mandate entry being corrected
  var correctingResult = 0;
  var changing = null;       // mandate id in the amend/cancel box

  /* ---------- tabs ---------- */
  var tabs = document.querySelectorAll("[data-tab]");
  function show(name) {
    tabs.forEach(function (t) { t.setAttribute("aria-pressed", String(t.getAttribute("data-tab") === name)); });
    document.querySelectorAll(".panel").forEach(function (p) { p.hidden = p.id !== "panel-" + name; });
    if (name === "todo") loadTodo();
    if (name === "calendar") loadCalendar();
    if (name === "recon") loadRecon();
    if (name === "log") loadLog();
    if (name === "record") loadDues();
  }
  tabs.forEach(function (t) { t.addEventListener("click", function () { flash(""); show(t.getAttribute("data-tab")); }); });
  function current() { var p = document.querySelector("[data-tab][aria-pressed=true]"); return p ? p.getAttribute("data-tab") : "todo"; }

  /* ---------- writes, with the confirm step ---------- */
  function post(body, done) {
    return api("POST", "api/entry", body).then(function (e) { byId("confirm").hidden = true; return refresh().then(function () { if (done) done(e); }); })
      .catch(function (err) {
        if (err.impact) {
          pending = { body: body, done: done };
          var list = byId("confirm-list"); clear(list);
          err.impact.forEach(function (x) { list.appendChild(el("li", "", x)); });
          byId("confirm").hidden = false; byId("confirm").scrollIntoView({ block: "nearest" });
          return;
        }
        fail(err);
      });
  }
  byId("confirm-yes").addEventListener("click", function () {
    if (!pending) return;
    var p = pending; pending = null; p.body.confirm = true; post(p.body, p.done);
  });
  byId("confirm-no").addEventListener("click", function () { pending = null; byId("confirm").hidden = true; flash("Not saved."); });

  function prepare(mandate, due, purpose) {
    api("POST", "api/message", { mandate: mandate, due: due, purpose: purpose })
      .then(function () { flash("Prepared. It is NOT sent: open it in WhatsApp or SMS, send it yourself, then press \u201cI sent it\u201d.", "ok"); return refresh(); })
      .catch(fail);
  }
  function markSent(seq) { post({ kind: "sent", target: seq }, function () { flash("Marked as sent by you.", "ok"); }); }

  /* ---------- one debit ---------- */
  function dueCard(d) {
    var box = el("div", "due " + d.tone);
    var head = el("div", "head");
    head.appendChild(el("span", "who", d.customer));
    head.appendChild(el("span", "ref", d.ref + " · " + d.railLabel));
    head.appendChild(el("span", "amt", money(d.amount, d.currency)));
    box.appendChild(head);
    box.appendChild(el("div", "meta", "Due " + d.date + " · planned " + stampText(d.planned) + " · cap " + money(d.cap, d.currency) + " · valid to " + d.mandateEnd));
    var st = el("p", "status"); st.appendChild(el("span", "chip " + d.tone, d.status.replace("_", " "))); st.appendChild(document.createTextNode(" " + d.statusText));
    box.appendChild(st);
    if (d.flags.length) {
      var ul = el("ul", "flags");
      d.flags.forEach(function (f) {
        var li = el("li", f.level, (f.level === "block" ? "Will not run: " : f.level === "warn" ? "Check: " : "") + f.text);
        if (f.rule) li.appendChild(el("span", "rule", "Rule: " + f.rule));
        ul.appendChild(li);
      });
      box.appendChild(ul);
    }
    if (d.next && d.next.action !== "none") {
      var nx = el("p", "next"); nx.appendChild(el("b", "", "Next: ")); nx.appendChild(document.createTextNode(d.next.text)); box.appendChild(nx);
    }
    // notice content, so the owner can check what the gateway sends
    if (d.notice.required || d.notice.exempt || !d.notice.ruleSet) {
      var det = el("details", "notice");
      det.appendChild(el("summary", "", d.notice.sentAt ? "Pre-debit notice: sent " + stampText(d.notice.sentAt) + (d.notice.via ? " by " + d.notice.via : "")
        : d.notice.exempt ? "Pre-debit notice: not needed" : !d.notice.ruleSet ? "Pre-debit notice: rule not set" : "Pre-debit notice: due by " + stampText(d.notice.deadline) + ", none recorded"));
      if (d.notice.exempt) det.appendChild(el("p", "", d.notice.exempt));
      var dl = el("dl");
      [["Merchant", d.notice.merchant || "(not set: Settings)"], ["Amount", d.notice.amount], ["Date and time", d.notice.when], ["Mandate reference", d.notice.ref], ["Reason", d.notice.reason || "(no purpose recorded)"]]
        .forEach(function (p) { dl.appendChild(el("dt", "", p[0])); dl.appendChild(el("dd", "", p[1])); });
      det.appendChild(dl);
      box.appendChild(det);
    }
    if (d.results.length) {
      var rd = el("details");
      rd.appendChild(el("summary", "", d.results.length + " recorded result" + (d.results.length > 1 ? "s" : "") + " · collected " + money(d.collected, d.currency)));
      d.results.forEach(function (r) {
        rd.appendChild(el("div", "", "#" + r.seq + " " + stampText(r.at) + " · " + r.outcome.replace("_", " ") + " · " + money(r.amount, d.currency) +
          (r.reason ? " · " + r.reasonLabel : "") + (r.gatewayRef ? " · ref " + r.gatewayRef : "") + " · cap then " + money(r.capThen, d.currency)));
      });
      box.appendChild(rd);
    }
    d.messages.forEach(function (m) {
      var mb = el("div", "msg");
      var stt = el("span", "state " + (m.sent ? "sent" : "unsent"), m.sent ? "Sent by you " + stampText(m.sent) : "Prepared " + stampText(m.prepared) + ": NOT sent");
      mb.appendChild(stt);
      mb.appendChild(document.createTextNode(" · " + (m.purpose === "paylink" ? "pay link for " + money(m.amount, d.currency) : "new-mandate request")));
      mb.appendChild(el("p", "", m.text));
      var acts = el("div", "acts");
      if (m.whatsapp) { var a = el("a", "", "Open in WhatsApp"); a.href = m.whatsapp; a.rel = "noopener noreferrer"; acts.appendChild(a); }
      if (m.sms) { var s = el("a", "", "Open in SMS"); s.href = m.sms; acts.appendChild(s); }
      if (!m.whatsapp) acts.appendChild(el("span", "", "No mobile number on the mandate: copy the text."));
      if (!m.sent) { var b = el("button", "", "I sent it"); b.type = "button"; b.addEventListener("click", function () { markSent(m.seq); }); acts.appendChild(b); }
      mb.appendChild(acts);
      box.appendChild(mb);
    });
    var acts2 = el("div", "acts");
    function act(label, fn) { var b = el("button", "", label); b.type = "button"; b.addEventListener("click", fn); acts2.appendChild(b); }
    if (d.status !== "collected" && d.status !== "waived") {
      act("Record a result", function () { toRecord(d.mandate, d.date); });
      if (d.notice.required && !d.notice.sentAt && d.presentations === 0) act("Record the notice", function () { toRecord(d.mandate, d.date, "n-at"); });
      if (!d.skipped && d.presentations === 0) act("Customer skipped it", function () { toRecord(d.mandate, d.date, "s-note"); });
    }
    (d.next.offer || []).forEach(function (o) {
      act(o === "paylink" ? "Prepare a pay link" : "Prepare a new-mandate request", function () { prepare(d.mandate, d.date, o); });
    });
    if (acts2.childNodes.length) box.appendChild(acts2);
    return box;
  }

  /* ---------- to do ---------- */
  function loadTodo() {
    return api("GET", "api/ladder").then(function (p) {
      var al = byId("alerts"); clear(al);
      p.alerts.forEach(function (a) {
        var box = el("div", "alert " + a.level);
        box.appendChild(el("strong", "", a.customer + " · " + a.ref + ": "));
        box.appendChild(document.createTextNode(a.text));
        if (a.offer.length) {
          var acts = el("div", "acts");
          a.offer.forEach(function (o) {
            var b = el("button", "", "Prepare a new-mandate request (attached to the " + a.due + " debit)"); b.type = "button";
            b.addEventListener("click", function () { prepare(a.mandate, a.due, o); }); acts.appendChild(b);
          });
          box.appendChild(acts);
        }
        al.appendChild(box);
      });
      var list = byId("todo"); clear(list);
      p.dues.forEach(function (d) { list.appendChild(dueCard(d)); });
      byId("todo-empty").hidden = p.dues.length + p.alerts.length > 0;
    }).catch(fail);
  }

  /* ---------- calendar ---------- */
  function loadCalendar() {
    var q = "?from=" + encodeURIComponent(byId("cal-from").value) + "&to=" + encodeURIComponent(byId("cal-to").value);
    return api("GET", "api/calendar" + q).then(function (p) {
      var box = byId("calendar"); clear(box);
      if (!p.rows.length) box.appendChild(el("p", "empty", "No debits fall in this range on the mandates recorded here."));
      p.rows.forEach(function (d) { box.appendChild(dueCard(d)); });
    }).catch(fail);
  }
  byId("cal-show").addEventListener("click", loadCalendar);

  /* ---------- reconciliation ---------- */
  function loadRecon() {
    var q = "?from=" + encodeURIComponent(byId("rec-from").value) + "&to=" + encodeURIComponent(byId("rec-to").value);
    byId("rec-csv").href = "api/recon.csv" + q;
    return api("GET", "api/recon" + q).then(function (p) {
      var tb = byId("recon-totals"); clear(tb);
      tb.appendChild(el("p", "hint", "From " + p.from + " to " + p.to + ", as of " + stampText(p.asOf) + "."));
      if (!p.totals.length) tb.appendChild(el("p", "empty", "No debits fall in this range on the mandates recorded here."));
      p.totals.forEach(function (t) {
        var c = t.currency;
        tb.appendChild(el("h3", "cur", c === "INR" ? "Rupee mandates" : "Peso mandates"));
        var g = el("div", "totals");
        function cell(label, value, tone) { var x = el("div", "c " + (tone || "")); x.appendChild(el("div", "n", value)); x.appendChild(el("div", "l", label)); g.appendChild(x); }
        cell("Due so far (" + t.dueCount + ")", money(t.dueAmount, c));
        cell("Collected", money(t.collected, c), "green");
        cell("Not collected", money(t.outstanding, c), t.outstanding ? "red" : "");
        cell("Failed / part (" + t.failed + ")", money(t.failedAmount, c), t.failed ? "red" : "");
        cell("Returned (" + t.returned + ")", money(t.returnedAmount, c), t.returned ? "red" : "");
        cell("No result recorded (" + t.noResult + ")", money(t.noResultAmount, c), t.noResult ? "red" : "");
        cell("Skipped by customer (" + t.skipped + ")", money(t.skippedAmount, c), t.skipped ? "amber" : "");
        if (t.cancelled) cell("Mandate cancelled (" + t.cancelled + ")", money(t.cancelledAmount, c), "red");
        cell("Waived by you", money(t.waived, c));
        if (t.over) cell("Collected over the due", money(t.over, c), "amber");
        cell("Upcoming (" + t.upcomingCount + ")", money(t.upcomingAmount, c));
        if (t.blocked) cell("Upcoming that will not run (" + t.blocked + ")", money(t.blockedAmount, c), "red");
        tb.appendChild(g);
      });
      var rows = byId("recon-rows"); clear(rows);
      p.rows.forEach(function (d) { rows.appendChild(dueCard(d)); });
    }).catch(fail);
  }
  byId("rec-show").addEventListener("click", loadRecon);
  byId("rec-print").addEventListener("click", function () { window.print(); });

  /* ---------- mandates ---------- */
  function fillSelect(sel, items, keep) {
    var was = keep ? sel.value : "";
    clear(sel);
    items.forEach(function (it) { var o = el("option", "", it.label); o.value = it.value; sel.appendChild(o); });
    if (was) sel.value = was;
  }
  function railInfo(rail) { return (state.choices.rails || []).filter(function (r) { return r.rail === rail; })[0] || {}; }
  function updateRail() {
    var r = railInfo(byId("m-rail").value), rbi = ["upi_autopay", "card", "ppi_wallet"].indexOf(byId("m-rail").value) >= 0;
    byId("m-category-field").hidden = !rbi;
    document.querySelectorAll(".cur-hint").forEach(function (h) { h.textContent = r.currency === "PHP" ? "pesos" : "rupees"; });
  }
  byId("m-rail").addEventListener("change", updateRail);

  function resetMandateForm() {
    correctingMandate = 0;
    byId("mform").reset();
    byId("m-time").value = "07:00";
    byId("mform-title").textContent = "Add a mandate";
    byId("m-save").textContent = "Add the mandate";
    byId("m-note-field").hidden = true; byId("m-cancel-edit").hidden = true;
    updateRail();
  }
  byId("m-cancel-edit").addEventListener("click", resetMandateForm);

  function startCorrect(m) {
    correctingMandate = m.seq;
    var d = m.data;
    byId("m-ref").value = d.ref; byId("m-rail").value = d.rail; byId("m-customer").value = d.customer; byId("m-phone").value = d.phone;
    byId("m-purpose").value = d.purpose; byId("m-category").value = d.category; byId("m-frequency").value = d.frequency; byId("m-start").value = d.start;
    byId("m-amount").value = plain(d.terms.amount); byId("m-cap").value = plain(d.terms.cap); byId("m-end").value = d.terms.end;
    byId("m-time").value = String(Math.floor(d.terms.debitTime / 60)).padStart(2, "0") + ":" + String(d.terms.debitTime % 60).padStart(2, "0");
    byId("mform-title").textContent = "Correct entry #" + m.seq + " (" + d.ref + ")";
    byId("m-save").textContent = "Save the correction"; byId("m-note-field").hidden = false; byId("m-cancel-edit").hidden = false;
    updateRail(); byId("mform-title").scrollIntoView({ block: "start" });
  }

  function startChange(m) {
    changing = m.id;
    var t = m.versions[m.versions.length - 1].terms;
    byId("change-box").hidden = false;
    byId("change-title").textContent = "Change or cancel " + m.data.ref + " (" + m.data.customer + ")";
    byId("a-from").value = state.today; byId("a-amount").value = plain(t.amount); byId("a-cap").value = plain(t.cap); byId("a-end").value = t.end;
    byId("a-time").value = String(Math.floor(t.debitTime / 60)).padStart(2, "0") + ":" + String(t.debitTime % 60).padStart(2, "0");
    byId("c-from").value = state.today; byId("c-note").value = "";
    byId("change-box").scrollIntoView({ block: "start" });
  }

  function renderMandates() {
    var box = byId("mandates"); clear(box);
    byId("mandates-empty").hidden = state.mandates.length > 0;
    state.mandates.forEach(function (m) {
      var d = m.data, cur = m.currency, t = m.versions[m.versions.length - 1].terms;
      var c = el("div", "mand");
      var h = el("div", "head");
      h.appendChild(el("strong", "", d.customer));
      h.appendChild(el("span", "chip " + (m.live ? "green" : "red"), m.live ? "live" : (m.cancelFrom ? "cancelled" : "ended")));
      h.appendChild(el("span", "ref", d.ref));
      c.appendChild(h);
      c.appendChild(el("div", "meta", m.railLabel + " · " + d.frequency + " from " + d.start + " · " + (d.purpose || "no purpose recorded") + (d.phone ? " · " + d.phone : "")));
      c.appendChild(el("div", "meta", "Latest terms: " + money(t.amount, cur) + " each cycle, cap " + money(t.cap, cur) + ", valid to " + t.end + ", debit at " + String(Math.floor(t.debitTime / 60)).padStart(2, "0") + ":" + String(t.debitTime % 60).padStart(2, "0")));
      if (m.versions.length > 1) {
        m.versions.slice(1).forEach(function (v) { c.appendChild(el("div", "meta", "Amended (#" + v.seq + ") from " + v.from + ": " + money(v.terms.amount, cur) + ", cap " + money(v.terms.cap, cur) + ", to " + v.terms.end)); });
      }
      if (m.cancelFrom) c.appendChild(el("div", "meta", "Cancelled by the " + m.cancelBy + " from " + m.cancelFrom + (m.cancelNote ? ": " + m.cancelNote : "")));
      var acts = el("div", "acts");
      var b1 = el("button", "", "Change or cancel"); b1.type = "button"; b1.addEventListener("click", function () { startChange(m); }); acts.appendChild(b1);
      var b2 = el("button", "", "Correct a typing mistake"); b2.type = "button"; b2.addEventListener("click", function () { startCorrect(m); }); acts.appendChild(b2);
      c.appendChild(acts);
      box.appendChild(c);
    });
  }

  byId("mform").addEventListener("submit", function (ev) {
    ev.preventDefault();
    var body = { kind: "mandate", ref: byId("m-ref").value, rail: byId("m-rail").value, customer: byId("m-customer").value, phone: byId("m-phone").value,
      purpose: byId("m-purpose").value, category: byId("m-category").value, frequency: byId("m-frequency").value, start: byId("m-start").value,
      amount: byId("m-amount").value, cap: byId("m-cap").value, end: byId("m-end").value, debitTime: byId("m-time").value };
    if (correctingMandate) { body.supersedes = correctingMandate; body.note = byId("m-note").value; }
    post(body, function () { flash(correctingMandate ? "Correction saved; the old entry stays in the log, marked corrected." : "Mandate added.", "ok"); resetMandateForm(); });
  });
  byId("aform").addEventListener("submit", function (ev) {
    ev.preventDefault();
    post({ kind: "amend", mandate: changing, from: byId("a-from").value, amount: byId("a-amount").value, cap: byId("a-cap").value, end: byId("a-end").value, debitTime: byId("a-time").value },
      function () { flash("Amendment saved.", "ok"); });
  });
  byId("cform").addEventListener("submit", function (ev) {
    ev.preventDefault();
    post({ kind: "cancel", mandate: changing, from: byId("c-from").value, cancelBy: byId("c-by").value, note: byId("c-note").value },
      function () { flash("Cancellation recorded.", "ok"); });
  });

  /* ---------- record ---------- */
  var dueRows = [], duesToken = 0;
  function loadDues(pick) {
    var token = ++duesToken; // only the latest request may fill the picker
    var mid = byId("r-mandate").value;
    var m = state.mandates.filter(function (x) { return x.id === mid; })[0];
    var sel = byId("r-due"); clear(sel);
    if (!m) { var o = el("option", "", "Add a mandate first"); o.value = ""; sel.appendChild(o); return Promise.resolve(); }
    var to = new Date(); to.setDate(to.getDate() + 62);
    return api("GET", "api/calendar?from=" + m.data.start + "&to=" + to.toISOString().slice(0, 10)).then(function (p) {
      if (token !== duesToken) return;
      dueRows = p.rows.filter(function (d) { return d.mandate === mid; });
      clear(sel);
      dueRows.slice().reverse().forEach(function (d) { var o = el("option", "", d.date + " · " + money(d.amount, d.currency) + " · " + d.status.replace("_", " ")); o.value = d.date; sel.appendChild(o); });
      if (!dueRows.length) { var o2 = el("option", "", "No debit dates yet"); o2.value = ""; sel.appendChild(o2); }
      var past = dueRows.filter(function (d) { return d.date <= state.today; });
      if (pick) sel.value = pick; else if (past.length) sel.value = past[past.length - 1].date;
      showDue();
    }).catch(fail);
  }
  function showDue() {
    var box = byId("r-due-detail"); clear(box);
    var d = dueRows.filter(function (x) { return x.date === byId("r-due").value; })[0];
    if (!d) return;
    byId("r-amount-hint").textContent = (d.currency === "PHP" ? "pesos" : "rupees") + "; expected " + money(d.amount, d.currency) + (byId("r-outcome").value === "failed" ? " (blank = the expected amount)" : "");
    box.appendChild(dueCard(d));
  }
  byId("r-mandate").addEventListener("change", function () { loadDues(); });
  byId("r-due").addEventListener("change", showDue);
  function outcomeChanged() { var o = byId("r-outcome").value; byId("r-reason-field").hidden = !(o === "failed" || o === "returned"); showDue(); }
  byId("r-outcome").addEventListener("change", outcomeChanged);

  function nowText() { var d = new Date(); function p(n) { return String(n).padStart(2, "0"); } return d.getFullYear() + "-" + p(d.getMonth() + 1) + "-" + p(d.getDate()) + " " + p(d.getHours()) + ":" + p(d.getMinutes()); }

  function toRecord(mandate, date, focus) {
    byId("r-mandate").value = mandate;
    show("record");
    loadDues(date).then(function () { if (focus) byId(focus).focus(); });
  }
  function stopCorrectResult() { correctingResult = 0; byId("r-note-field").hidden = true; byId("r-stop").hidden = true; byId("r-save").textContent = "Record the result"; }
  byId("r-stop").addEventListener("click", stopCorrectResult);

  byId("rform").addEventListener("submit", function (ev) {
    ev.preventDefault();
    var o = byId("r-outcome").value;
    var body = { kind: "result", mandate: byId("r-mandate").value, due: byId("r-due").value, outcome: o, reason: (o === "failed" || o === "returned") ? byId("r-reason").value : "",
      amount: byId("r-amount").value, at: byId("r-at").value || nowText(), gatewayRef: byId("r-gw").value };
    if (correctingResult) { body.supersedes = correctingResult; body.note = byId("r-note").value; }
    post(body, function () {
      flash("Result recorded.", "ok"); stopCorrectResult();
      byId("r-amount").value = ""; byId("r-gw").value = ""; byId("r-at").value = "";
      loadDues(body.due);
    });
  });
  byId("nform").addEventListener("submit", function (ev) {
    ev.preventDefault();
    post({ kind: "notice", mandate: byId("r-mandate").value, due: byId("r-due").value, at: byId("n-at").value, via: byId("n-via").value },
      function () { flash("Notice recorded.", "ok"); byId("n-at").value = ""; loadDues(byId("r-due").value); });
  });
  byId("sform").addEventListener("submit", function (ev) {
    ev.preventDefault();
    post({ kind: "skip", mandate: byId("r-mandate").value, due: byId("r-due").value, note: byId("s-note").value },
      function () { flash("Skip recorded: this debit counts as not collected.", "ok"); loadDues(byId("r-due").value); });
  });
  byId("import-run").addEventListener("click", function () {
    var f = byId("import-file").files[0];
    if (!f) { flash("Choose a CSV file first.", "bad"); return; }
    f.text().then(function (text) { return api("POST", "api/import", text, true); }).then(function (p) {
      var rep = byId("import-report"); rep.hidden = false;
      rep.textContent = p.added + " result(s) added." + (p.skipped.length ? "\nSkipped:\n" + p.skipped.join("\n") : "");
      flash(p.added + " result(s) imported.", "ok"); return refresh();
    }).catch(function (err) { var rep = byId("import-report"); rep.hidden = false; rep.textContent = err.message; fail(err); });
  });

  /* ---------- log ---------- */
  function describe(e, names) {
    var who = e.mandate ? (names[e.mandate] || e.mandate) + " · " : "";
    var due = e.due ? "debit " + e.due + " · " : "";
    switch (e.kind) {
      case "mandate": return "Mandate " + e.data.ref + " for " + e.data.customer + ", " + e.data.rail + ", from " + e.data.start + ", amount " + plain(e.data.terms.amount) + ", cap " + plain(e.data.terms.cap) + ", to " + e.data.terms.end;
      case "amend": return who + "amended from " + e.from + ": amount " + plain(e.terms.amount) + ", cap " + plain(e.terms.cap) + ", to " + e.terms.end;
      case "cancel": return who + "cancelled by the " + e.cancelBy + " from " + e.from;
      case "skip": return who + due + "customer skipped it";
      case "notice": return who + due + "notice sent " + stampText(e.at) + (e.via ? " by " + e.via : "");
      case "result": return who + due + e.result.outcome + " " + plain(e.result.amount) + " at " + stampText(e.result.at) + (e.result.reason ? " (" + e.result.reason + ")" : "") + (e.result.gatewayRef ? " ref " + e.result.gatewayRef : "");
      case "message": return who + due + e.message.purpose + " message PREPARED (not sent)";
      case "sent": return who + due + "you marked message #" + e.target + " sent at " + stampText(e.at);
      case "void": return "voided entry #" + e.target;
    }
    return e.kind;
  }
  function loadLog() {
    return api("GET", "api/log").then(function (p) {
      var box = byId("log"); clear(box);
      if (!p.entries.length) box.appendChild(el("p", "empty", "The log is empty."));
      p.entries.forEach(function (e) {
        var dead = p.dead[e.seq];
        var row = el("div", "logrow" + (dead ? " dead" : ""));
        var h = el("div", "lh");
        h.appendChild(el("span", "seq", "#" + e.seq)); h.appendChild(el("span", "kind", e.kind));
        h.appendChild(el("span", "rec", "recorded " + e.recorded.replace("T", " ").replace("Z", " UTC")));
        if (e.supersedes) h.appendChild(el("span", "rec", "corrects #" + e.supersedes));
        row.appendChild(h);
        row.appendChild(el("div", "body", describe(e, p.mandates) + (e.note ? ". Note: " + e.note : "")));
        if (dead) row.appendChild(el("div", "deadwhy", dead));
        if (!dead && e.kind !== "void") {
          var acts = el("div", "acts");
          var v = el("button", "", "Void"); v.type = "button";
          v.addEventListener("click", function () {
            var why = window.prompt("Why is entry #" + e.seq + " being voided? It stays in the log, marked void.");
            if (why) post({ kind: "void", target: e.seq, note: why }, function () { flash("Entry #" + e.seq + " voided.", "ok"); loadLog(); });
          });
          acts.appendChild(v);
          if (e.kind === "result") {
            var c = el("button", "", "Correct"); c.type = "button";
            c.addEventListener("click", function () {
              correctingResult = e.seq;
              toRecord(e.mandate, e.due);
              byId("r-outcome").value = e.result.outcome; outcomeChanged();
              if (e.result.reason) byId("r-reason").value = e.result.reason;
              byId("r-amount").value = plain(e.result.amount); byId("r-at").value = stampText(e.result.at); byId("r-gw").value = e.result.gatewayRef || "";
              byId("r-fixing").textContent = "#" + e.seq; byId("r-note-field").hidden = false; byId("r-stop").hidden = false; byId("r-save").textContent = "Save the correction";
            });
            acts.appendChild(c);
          }
          row.appendChild(acts);
        }
        box.appendChild(row);
      });
    }).catch(fail);
  }

  /* ---------- settings ---------- */
  function figRow(f, cur) {
    var row = el("div", "fig");
    row.appendChild(el("div", "lab", f.label));
    var val = el("div", "val");
    var basis = el("span", "basis" + (f.set ? (f.basis === "set by you" ? " owner" : "") : " unset"), f.basis);
    val.appendChild(basis);
    val.appendChild(document.createTextNode(" " + (f.set ? (f.unit === "minor" ? money(f.value, cur) : f.value + " " + f.unit) : "NOT SET")));
    row.appendChild(val);
    row.appendChild(el("div", "src", f.source));
    var id = "rule-" + f.key.replace(/[^a-z0-9]/g, "-");
    var lab = el("label", "", "Your figure" + (f.unit === "minor" ? " (" + (cur === "PHP" ? "pesos" : "rupees") + ")" : "")); lab.htmlFor = id;
    var inp = el("input"); inp.type = "text"; inp.id = id; inp.setAttribute("data-rule", f.key); inp.autocomplete = "off";
    inp.value = state.settings.rules[f.key] || "";
    row.appendChild(lab); row.appendChild(inp);
    return row;
  }
  function renderSettings() {
    var s = state.settings;
    byId("st-merchant").value = s.merchant; byId("st-upi").value = s.upiId; byId("st-phlink").value = s.phPayLink;
    byId("st-mlin").value = s.mandateLinkIn; byId("st-mlph").value = s.mandateLinkPh; byId("st-warn").value = s.expiryWarnDays; byId("st-gap").value = s.retryGapDays;
    var box = byId("rules"); clear(box);
    state.rules.forEach(function (r) {
      var c = el("div", "rule-card");
      c.appendChild(el("h3", "", r.label + " (" + r.currency + ")"));
      if (r.note) c.appendChild(el("p", "rnote", r.note));
      c.appendChild(figRow(r.noticeHours, r.currency));
      c.appendChild(figRow(r.retries, r.currency));
      c.appendChild(figRow(r.limitStandard, r.currency));
      c.appendChild(figRow(r.limitHigh, r.currency));
      var pk = el("div", "fig");
      pk.appendChild(el("div", "lab", "Hours the rail does not run debits"));
      var v = el("div", "val"); v.appendChild(el("span", "basis" + (r.peakBasis === "not set" ? " unset" : r.peakBasis === "set by you" ? " owner" : ""), r.peakBasis));
      v.appendChild(document.createTextNode(" " + (r.peakBasis === "not set" ? "NOT SET (no hours avoided)" : r.peakText))); pk.appendChild(v);
      if (r.peakSource) pk.appendChild(el("div", "src", r.peakSource));
      var id = "rule-" + r.rail + "-peak";
      var lab = el("label", "", "Your windows, like 10:00-13:00, 17:00-21:30, or none"); lab.htmlFor = id;
      var inp = el("input"); inp.type = "text"; inp.id = id; inp.setAttribute("data-rule", r.rail + ".peak"); inp.autocomplete = "off"; inp.value = state.settings.rules[r.rail + ".peak"] || "";
      pk.appendChild(lab); pk.appendChild(inp);
      c.appendChild(pk);
      box.appendChild(c);
    });
  }
  byId("setform").addEventListener("submit", function (ev) {
    ev.preventDefault();
    var rules = {};
    document.querySelectorAll("[data-rule]").forEach(function (i) { if (i.value.trim()) rules[i.getAttribute("data-rule")] = i.value.trim(); });
    api("PUT", "api/settings", { merchant: byId("st-merchant").value, upiId: byId("st-upi").value, phPayLink: byId("st-phlink").value,
      mandateLinkIn: byId("st-mlin").value, mandateLinkPh: byId("st-mlph").value, expiryWarnDays: parseInt(byId("st-warn").value, 10) || 0,
      retryGapDays: parseInt(byId("st-gap").value, 10) || 0, rules: rules })
      .then(function () { flash("Settings saved.", "ok"); return refresh(); }).catch(fail);
  });

  /* ---------- state ---------- */
  function refresh() {
    return api("GET", "api/state").then(function (p) {
      state = p;
      byId("data-file").textContent = "Data file: " + p.dataFile;
      byId("data-file-full").textContent = p.dataFile;
      byId("now-text").textContent = stampText(p.now);
      byId("csv-columns").textContent = p.resultColumns.join(",");
      fillSelect(byId("m-rail"), p.choices.rails.map(function (r) { return { value: r.rail, label: r.label + " (" + r.currency + ")" }; }), true);
      fillSelect(byId("m-frequency"), p.choices.frequencies, true);
      fillSelect(byId("r-reason"), p.choices.reasons.map(function (r) { return { value: r.value, label: r.label + (r.retry === "true" ? "" : " (no retry)") }; }), true);
      fillSelect(byId("r-mandate"), p.mandates.map(function (m) { return { value: m.id, label: m.data.customer + " · " + m.data.ref }; }), true);
      updateRail();
      renderMandates();
      renderSettings();
      var tab = current();
      if (tab === "todo") return loadTodo();
      if (tab === "calendar") return loadCalendar();
      if (tab === "recon") return loadRecon();
      if (tab === "log") return loadLog();
      if (tab === "record") return loadDues(byId("r-due").value);
    });
  }

  function iso(d) { function p(n) { return String(n).padStart(2, "0"); } return d.getFullYear() + "-" + p(d.getMonth() + 1) + "-" + p(d.getDate()); }
  var t = new Date(), a = new Date(), b = new Date(), m0 = new Date(t.getFullYear(), t.getMonth(), 1), m1 = new Date(t.getFullYear(), t.getMonth() + 1, 0);
  a.setDate(t.getDate() - 7); b.setDate(t.getDate() + 45);
  byId("cal-from").value = iso(a); byId("cal-to").value = iso(b);
  byId("rec-from").value = iso(m0); byId("rec-to").value = iso(m1);
  byId("m-time").value = "07:00";
  outcomeChanged();
  refresh().catch(fail);
})();
