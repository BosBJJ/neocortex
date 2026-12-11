"use strict";

// ---------------------------------------------------------------------------
// Helpers

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];

const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) =>
  ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

// Tagged template that HTML-escapes every interpolated value unless wrapped in raw().
class Raw { constructor(s) { this.s = s; } }
const raw = (s) => new Raw(s);
function html(strings, ...vals) {
  return strings.reduce((out, str, i) => {
    const v = vals[i - 1];
    const s = v instanceof Raw ? v.s : Array.isArray(v) ? v.map((x) => (x instanceof Raw ? x.s : esc(x))).join("") : esc(v);
    return out + s + str;
  });
}

function highlight(text, terms) {
  let out = esc(text);
  if (!terms || !terms.length) return out;
  const pats = terms
    .filter(Boolean)
    .sort((a, b) => b.length - a.length)
    .map((t) => {
      const pat = esc(t).replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replace(/ /g, "[^\\p{L}\\p{N}]+");
      // Like the search: a last word of 3 letters or fewer is a whole word (or its plural).
      const last = t.split(" ").pop();
      return last.length <= 3 ? pat + "s?(?![\\p{L}\\p{N}])" : pat;
    });
  const re = new RegExp(`(?<![\\p{L}\\p{N}])(${pats.join("|")})`, "giu");
  return out.replace(re, "<mark>$1</mark>");
}

const fmtDate = (d) => new Date(d).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
const fmtSize = (n) => (n > 1 << 20 ? (n / (1 << 20)).toFixed(1) + " MB" : Math.max(1, Math.round(n / 1024)) + " KB");
// Server messages start lower-case; show them as sentences.
const capFirst = (s) => (s ? s[0].toUpperCase() + s.slice(1) : s);
const splitTags = (s) => s.split(",").map((t) => t.trim()).filter(Boolean);
// Class dates are local "YYYY-MM-DD" strings.
const todayISO = () => { const d = new Date(); return new Date(d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 10); };
const fmtClassDate = (iso) => {
  if (!iso) return "";
  const [y, m, d] = iso.split("-").map(Number);
  const dt = new Date(y, m - 1, d);
  return dt.toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric", ...(y !== new Date().getFullYear() ? { year: "numeric" } : {}) });
};
const classDateChip = (iso) => (iso ? html`<span class="chip date" title="Class date">📅 ${fmtClassDate(iso)}</span>` : "");
// Does this browser's locale write dates day-first (31/12)?
const DAY_FIRST = (() => {
  const parts = new Intl.DateTimeFormat().formatToParts(new Date(2020, 11, 31)).map((p) => p.type);
  return parts.indexOf("day") < parts.indexOf("month");
})();

let toastTimer;
function toast(msg) {
  const t = $("#toast");
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (t.hidden = true), 2500);
}

// Loads for the page being shown; cancelled when the student moves on, so a
// slow page (vocab of every textbook) can't replace the one they went to.
let pageLoads = new AbortController();
const never = () => new Promise(() => {}); // a cancelled load just stops

async function api(method, path, body) {
  const opts = { method, headers: { "X-NoteKeeper": "1" }, credentials: "same-origin" };
  if (body instanceof FormData) opts.body = body;
  else if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  if (method === "GET") opts.signal = pageLoads.signal; // saves are never cancelled
  try {
    return await apiFetch(path, opts);
  } catch (err) {
    if (err.name === "AbortError") return never();
    throw err;
  }
}

async function apiFetch(path, opts) {
  const res = await fetch(path, opts);
  if (res.status === 401 && !["/api/login", "/api/password", "/api/me", "/api/restore", "/api/recover", "/api/recovery-key"].includes(path)) {
    showAuth("Your session has ended. Please log in again.");
    throw new Error("unauthorized");
  }
  if (res.status === 204) return null;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(capFirst(data.error) || `Request failed (${res.status})`);
  return data;
}

// ---------------------------------------------------------------------------
// Auth

let authMode = "login";

function setAuthMode(mode) {
  authMode = mode;
  $$(".tab").forEach((t) => t.classList.toggle("active", t.dataset.mode === mode));
  $$(".register-only").forEach((el) => (el.hidden = mode !== "register"));
  $$(".login-only").forEach((el) => (el.hidden = mode !== "login"));
  $("#auth-form").hidden = mode === "restore" || mode === "recover";
  $("#restore-form").hidden = mode !== "restore";
  $("#recover-form").hidden = mode !== "recover";
  $("#recover-error").textContent = "";
  $("#auth-submit").textContent = mode === "login" ? "Log in" : "Create account";
  $("#auth-form").password.autocomplete = mode === "login" ? "current-password" : "new-password";
  $("#auth-error").textContent = "";
}

function showAuth(msg = "") {
  $("#app").hidden = true;
  $("#auth").hidden = false;
  $("#auth-error").textContent = msg;
  $("#auth-form").password.value = "";
}

async function showApp(username, hasRecoveryKey = true) {
  $("#auth").hidden = true;
  $("#app").hidden = false;
  $("#username").textContent = username;
  $("#rk-nag").hidden = hasRecoveryKey || sessionStorage.getItem("neocortex.rk-later") === username;
  await route();
}

$$(".tab").forEach((t) => t.addEventListener("click", () => setAuthMode(t.dataset.mode)));

$("#auth-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = e.target;
  const btn = $("#auth-submit");
  const username = f.username.value.trim();
  const password = f.password.value;
  $("#auth-error").textContent = "";
  if (authMode === "register") {
    if (password.length < 10) return ($("#auth-error").textContent = "Password must be at least 10 characters.");
    if (password !== f.confirm.value) return ($("#auth-error").textContent = "Passwords do not match.");
  }
  btn.disabled = true;
  btn.textContent = authMode === "login" ? "Unlocking…" : "Creating…";
  try {
    const reg = authMode === "register" ? await api("POST", "/api/register", { username, password }) : null;
    const me = await api("POST", "/api/login", { username, password });
    f.password.value = f.confirm.value = "";
    setAuthMode("login");
    await showApp(me.username, me.has_recovery_key);
    if (reg?.recovery_key) showRecoveryKey(reg.recovery_key, me.username);
  } catch (err) {
    $("#auth-error").textContent = err.message;
  } finally {
    btn.disabled = false;
    btn.textContent = authMode === "login" ? "Log in" : "Create account";
  }
});

// Restore from a backup file (login screen). XHR rather than fetch, to show
// upload progress for big backups.
$("#restore-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const f = e.target.elements;
  const file = f.file.files[0];
  if (!file) return;
  const fd = new FormData(); // order matters: the server reads password before the file
  fd.append("password", f.password.value);
  fd.append("username", f.username.value.trim());
  fd.append("file", file, file.name);
  const status = $("#restore-status"), bar = $("#restore-progress"), btn = $("#restore-submit");
  $("#restore-error").textContent = "";
  btn.disabled = true;
  bar.hidden = false;
  bar.value = 0;
  const xhr = new XMLHttpRequest();
  xhr.open("POST", "/api/restore");
  xhr.setRequestHeader("X-NoteKeeper", "1");
  xhr.upload.onprogress = (ev) => {
    if (!ev.lengthComputable) return;
    bar.value = ev.loaded / ev.total;
    status.textContent = ev.loaded < ev.total
      ? `Uploading… ${Math.round((100 * ev.loaded) / ev.total)}%`
      : "Checking every file…";
  };
  const done = (msg) => {
    btn.disabled = false;
    bar.hidden = true;
    status.textContent = "";
    if (msg) $("#restore-error").textContent = msg;
  };
  xhr.onerror = () => done("The upload failed. Is the app still running?");
  xhr.onload = async () => {
    let data = {};
    try { data = JSON.parse(xhr.responseText); } catch {}
    if (xhr.status !== 201) return done(capFirst(data.error) || `Restore failed (${xhr.status})`);
    status.textContent = "Restored. Logging in…";
    try {
      const me = await api("POST", "/api/login", { username: data.username, password: f.password.value });
      e.target.reset();
      done();
      setAuthMode("login");
      toast(`Restored ${data.username}'s notes and slides`);
      await showApp(me.username, me.has_recovery_key);
    } catch (err) {
      done(err.message);
    }
  };
  xhr.send(fd);
});

// ---------------------------------------------------------------------------
// Recovery key: shown once (after creating an account, making a new one from
// the account menu, or using one to set a new password).

const rkDialog = $("#rk-dialog");
let rkUser = "";
function showRecoveryKey(key, username) {
  rkUser = username;
  $("#rk-key").textContent = key;
  $("#rk-saved").checked = false;
  $("#rk-done").disabled = true;
  rkDialog.showModal();
}
// Can't be closed (Esc) until the student says it's saved.
rkDialog.addEventListener("cancel", (e) => { if (!$("#rk-saved").checked) e.preventDefault(); });
rkDialog.addEventListener("close", () => { $("#rk-key").textContent = ""; });
$("#rk-saved").addEventListener("change", (e) => { $("#rk-done").disabled = !e.target.checked; });
$("#rk-copy").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText($("#rk-key").textContent);
    toast("Recovery key copied");
  } catch {
    getSelection().selectAllChildren($("#rk-key"));
    toast("Select the key and copy it (Ctrl+C)");
  }
});
$("#rk-download").addEventListener("click", () => {
  const text = `Neocortex recovery key\n\nUsername: ${rkUser}\nRecovery key: ${$("#rk-key").textContent}\n` +
    `Made: ${new Date().toLocaleString()}\n\nIf you forget your password: on the login screen, click "Forgot your password?"\n` +
    `and enter this key. Keep it somewhere safe and private. A newer key replaces this one.\n`;
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
  a.download = `neocortex-recovery-key-${rkUser}.txt`;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
});

// Making a new key (account menu, or the reminder bar).
const rkNewDialog = $("#rk-new-dialog");
function askNewRecoveryKey() {
  $("#rk-new-form").reset();
  $("#rk-new-error").textContent = "";
  $("#rk-new-text").textContent = $("#rk-nag").hidden
    ? "Make a new recovery key, for example if you lost yours or someone may have seen it. Your old key stops working."
    : "A recovery key lets you set a new password if you forget yours.";
  rkNewDialog.showModal();
}
$("#btn-recovery").addEventListener("click", askNewRecoveryKey);
$("#rk-nag-create").addEventListener("click", askNewRecoveryKey);
$("#rk-nag-later").addEventListener("click", () => {
  sessionStorage.setItem("neocortex.rk-later", $("#username").textContent);
  $("#rk-nag").hidden = true;
});
$("#rk-new-cancel").addEventListener("click", () => rkNewDialog.close());
$("#rk-new-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  try {
    const res = await api("POST", "/api/recovery-key", { password: e.target.password.value });
    rkNewDialog.close();
    $("#rk-nag").hidden = true;
    showRecoveryKey(res.recovery_key, $("#username").textContent);
  } catch (err) {
    $("#rk-new-error").textContent = err.message;
  }
});

// Forgot password: recovery key + new password.
$("#btn-forgot").addEventListener("click", () => {
  setAuthMode("recover");
  const user = $("#auth-form").username.value.trim();
  if (user) $("#recover-form").username.value = user;
  $("#recover-form").key.focus();
});
$("#btn-recover-back").addEventListener("click", () => setAuthMode("login"));
$("#recover-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = e.target;
  const err = $("#recover-error"), btn = $("#recover-submit");
  err.textContent = "";
  if (f.password.value !== f.confirm.value) return (err.textContent = "Passwords do not match.");
  btn.disabled = true;
  btn.textContent = "Checking…";
  try {
    const username = f.username.value.trim(), password = f.password.value;
    const res = await api("POST", "/api/recover", { username, recovery_key: f.key.value, new_password: password });
    const me = await api("POST", "/api/login", { username, password });
    f.reset();
    setAuthMode("login");
    await showApp(me.username, me.has_recovery_key);
    toast("Password changed");
    showRecoveryKey(res.recovery_key, me.username);
  } catch (ex) {
    err.textContent = ex.message;
  } finally {
    btn.disabled = false;
    btn.textContent = "Set new password";
  }
});

$("#btn-backup").addEventListener("click", () => {
  toast("Downloading backup… It opens with your current password.");
});

$("#btn-logout").addEventListener("click", async () => {
  await api("POST", "/api/logout").catch(() => {});
  location.hash = "";
  showAuth();
});

// Account menu (top right)
const userBtn = $("#user-btn"), userMenu = $("#user-dropdown");
function setMenu(open) {
  userMenu.hidden = !open;
  userBtn.setAttribute("aria-expanded", String(open));
}
userBtn.addEventListener("click", (e) => { e.stopPropagation(); setMenu(userMenu.hidden); });
document.addEventListener("click", () => setMenu(false));
document.addEventListener("keydown", (e) => { if (e.key === "Escape") setMenu(false); });

const pwDialog = $("#pw-dialog");
$("#btn-password").addEventListener("click", () => {
  $("#pw-form").reset();
  $("#pw-error").textContent = "";
  pwDialog.showModal();
});
$("#pw-cancel").addEventListener("click", () => pwDialog.close());
$("#pw-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = e.target;
  if (f.new.value !== f.confirm.value) return ($("#pw-error").textContent = "New passwords do not match.");
  try {
    await api("POST", "/api/password", { old_password: f.old.value, new_password: f.new.value });
    pwDialog.close();
    toast("Password changed");
  } catch (err) {
    $("#pw-error").textContent = err.message;
  }
});

// ---------------------------------------------------------------------------
// Routing:  #/all  #/notes  #/slides  (lists; ?course=<name>)
//           #/notes/new  #/notes/<id>  #/slides/<id>?p=3  #/search?q=...

function parseHash() {
  const h = location.hash.replace(/^#\/?/, "") || "all";
  const [path, qs] = h.split("?");
  return { parts: path.split("/").map(decodeURIComponent), params: new URLSearchParams(qs || "") };
}

function link(path, params = {}) {
  const qs = new URLSearchParams(Object.entries(params).filter(([, v]) => v)).toString();
  return "#/" + path + (qs ? "?" + qs : "");
}

let currentCourse = "";
let currentSubject = ""; // set when browsing a whole subject, e.g. "Business"
let currentUnlisted = false; // browsing items with no class or subject

// The current course or subject filter, as link/query params.
const scope = () => {
  const o = {};
  if (currentUnlisted) return { unlisted: "1" };
  if (currentSubject) o.subject = currentSubject;
  if (currentCourse) o.course = currentCourse;
  return o;
};
const scopeLabel = () => currentCourse || currentSubject || (currentUnlisted ? "Unlisted" : "all courses");
const scopeQuery = () => { const p = new URLSearchParams(scope()).toString(); return p ? "?" + p : ""; };
let leaveGuard = null; // returns a promise; used to flush unsaved note edits

async function route() {
  if (leaveGuard) {
    await leaveGuard();
    leaveGuard = null;
  }
  stopStudyKeys();
  const { parts, params } = parseHash();
  currentCourse = params.get("course") || "";
  currentSubject = params.get("subject") || "";
  currentUnlisted = params.get("unlisted") === "1" && !currentCourse && !currentSubject;
  const [section, id] = parts;
  if (section !== "search") $("#search-input").value = "";
  pageLoads.abort();
  pageLoads = new AbortController();
  const mine = pageLoads;
  const main = $("#main");
  const slow = setTimeout(() => mine === pageLoads && main.classList.add("loading"), 300);
  loadCourses();
  try {
    if (section === "notes" && id) await viewNote(id);
    else if (section === "slides" && id) await viewSlide(id, Number(params.get("p")) || 0, params.get("q") || "");
    else if (section === "slide-notes") await listSlideNotes();
    else if (section === "search") await runSearch(params.get("q") || "");
    else if (section === "vocab" && !currentUnlisted) await listVocab(params.get("sort") || "important");
    else if (section === "flashcards" && !currentUnlisted) await listFlashcards(params);
    else await listLibrary(TYPE_LABELS[section] ? section : "all");
  } catch (err) {
    if (err.message !== "unauthorized") $("#main").innerHTML = html`<p class="error">${err.message}</p>`;
  } finally {
    clearTimeout(slow);
    if (mine === pageLoads) main.classList.remove("loading");
  }
}

window.addEventListener("hashchange", route);

async function loadCourses() {
  const { courses, subjects: subjectOnly, unlisted } = await loadPlaces();
  const { parts, params } = parseHash();
  const onSearch = parts[0] === "search";
  const keep = ["vocab", "flashcards", "slide-notes"].includes(parts[0]) && !parts[1] ? parts[0] : "all"; // stay on this tab
  const target = (p) => (onSearch ? link("search", { ...p, q: params.get("q") || "" }) : link(keep, p));
  const courseItem = (c) => html`<li><a href="${target({ course: c.name })}" class="${c.name === currentCourse ? "active" : ""}">
      <span>${c.name}</span><span class="count">${c.notes + c.slides}</span></a></li>`;

  // Group courses under their subject; courses without one are listed after.
  const bySubject = new Map();
  const loose = [];
  for (const c of courses) {
    if (!c.subject) { loose.push(c); continue; }
    if (!bySubject.has(c.subject)) bySubject.set(c.subject, []);
    bySubject.get(c.subject).push(c);
  }
  // Subjects that only have notes or slides attached to the whole subject.
  const ownCount = (sub) => {
    const o = subjectOnly.find((x) => x.name.toLowerCase() === sub.toLowerCase());
    return o ? o.notes + o.slides : 0;
  };
  for (const o of subjectOnly) {
    if (![...bySubject.keys()].some((k) => k.toLowerCase() === o.name.toLowerCase())) bySubject.set(o.name, []);
  }
  const subjects = [...bySubject.keys()].sort((a, b) => a.localeCompare(b));
  const groups = subjects.map((sub) => {
    const list = bySubject.get(sub);
    const total = list.reduce((n, c) => n + c.notes + c.slides, ownCount(sub));
    return html`<li class="subject-group">
      <a href="${target({ subject: sub })}" class="subject ${sub === currentSubject ? "active" : ""}"><span>${sub}</span><span class="count">${total}</span></a>
      <ul>${raw(list.map(courseItem).join(""))}</ul></li>`;
  }).join("");
  const all = html`<li><a href="${target({})}" class="${!currentCourse && !currentSubject && !currentUnlisted ? "active" : ""}"><span>All courses</span><span class="count"></span></a></li>`;
  const unlistedCount = unlisted.notes + unlisted.slides;
  const unlistedItem = unlistedCount || currentUnlisted
    ? html`<li class="unlisted-item"><a href="${onSearch ? target({ unlisted: "1" }) : link("all", { unlisted: "1" })}" class="${currentUnlisted ? "active" : ""}" title="Notes and slides without a class or subject"><span>Unlisted</span><span class="count">${unlistedCount}</span></a></li>`
    : "";
  $("#course-list").innerHTML = all + groups +
    (subjects.length && loose.length ? html`<li class="subject-label">Other courses</li>` : "") +
    loose.map(courseItem).join("") + unlistedItem +
    (courses.length || subjects.length ? "" : html`<li class="hint course-hint">Pick a class or subject for a note or slide deck to group it here.</li>`);
  $("#course-options").innerHTML = courses.map((c) => html`<option value="${c.name}">`).join("");
  $("#subject-options").innerHTML = allSubjects().map((sub) => html`<option value="${sub}">`).join("");
}

// ---------------------------------------------------------------------------
// Where a note or slide deck belongs: a class, a whole subject, or Unlisted.
// One picker for the note editor, slide details, uploads and "Attach to…".

let places = { courses: [], subjects: [], unlisted: { notes: 0, slides: 0 } };

async function loadPlaces() {
  const [courses, extra] = await Promise.all([
    api("GET", "/api/courses").catch(() => []),
    api("GET", "/api/subjects").catch(() => ({ subjects: [], unlisted: { notes: 0, slides: 0 } })),
  ]);
  places = { courses, subjects: extra.subjects, unlisted: extra.unlisted };
  return places;
}

const sameName = (a, b) => (a || "").toLowerCase() === (b || "").toLowerCase();

// Every subject: those of classes, and those with notes or slides of their own.
function allSubjects(p = places) {
  const out = [];
  for (const name of [...p.courses.map((c) => c.subject), ...p.subjects.map((x) => x.name)]) {
    if (name && !out.some((o) => sameName(o, name))) out.push(name);
  }
  return out.sort((a, b) => a.localeCompare(b));
}

const placeValue = (course, subject) => (course ? "c:" + course : subject ? "s:" + subject : "");
const placeLabel = (course, subject) => course || (subject ? `${subject} (whole subject)` : "Unlisted");
// Link params for the page that lists an item.
const placeScope = (course, subject) => (course ? { course } : subject ? { subject } : { unlisted: "1" });

function placePicker(course = "", subject = "", { label = "Class or subject", unlisted = true } = {}) {
  const p = places;
  const selected = placeValue(course, subject).toLowerCase();
  const bySubject = new Map(allSubjects(p).map((sub) => [sub, []]));
  const loose = [];
  for (const c of p.courses) {
    const key = c.subject && [...bySubject.keys()].find((k) => sameName(k, c.subject));
    if (key) bySubject.get(key).push(c.name);
    else loose.push(c.name);
  }
  // A class or subject typed earlier but not saved anywhere yet.
  if (course && !p.courses.some((c) => sameName(c.name, course))) loose.push(course);
  if (!course && subject && ![...bySubject.keys()].some((k) => sameName(k, subject))) bySubject.set(subject, []);
  const opt = (value, text) => html`<option value="${value}" ${value.toLowerCase() === selected ? "selected" : ""}>${text}</option>`;
  const groups = [...bySubject.keys()].sort((a, b) => a.localeCompare(b)).map((sub) => html`
    <optgroup label="${sub}">
      ${raw(opt("s:" + sub, `${sub} (whole subject)`))}
      ${raw(bySubject.get(sub).sort((a, b) => a.localeCompare(b)).map((c) => opt("c:" + c, c)).join(""))}
    </optgroup>`).join("");
  const others = loose.length ? html`<optgroup label="${bySubject.size ? "Classes without a subject" : "Classes"}">
      ${raw(loose.sort((a, b) => a.localeCompare(b)).map((c) => opt("c:" + c, c)).join(""))}</optgroup>` : "";
  return html`
    <div class="place-picker">
      <label>${label}
        <select name="place">
          ${unlisted
            ? raw(opt("", "Unlisted (no class or subject)"))
            : raw('<option value="" disabled selected hidden>Pick a class or subject…</option>')}
          ${raw(groups)}${raw(others)}
          <optgroup label="New">
            <option value="+class">+ New class…</option>
            <option value="+subject">+ New subject…</option>
          </optgroup>
        </select>
      </label>
      <div class="place-new" data-for="+class" hidden>
        <label>New class name <input name="newClass" maxlength="80" placeholder="e.g. BUS 110" autocomplete="off"></label>
        <label>Its subject (optional) <input name="newClassSubject" maxlength="80" list="subject-options" placeholder="e.g. Business" autocomplete="off"></label>
      </div>
      <div class="place-new" data-for="+subject" hidden>
        <label>New subject name <input name="newSubject" maxlength="80" list="subject-options" placeholder="e.g. Business" autocomplete="off"></label>
      </div>
    </div>`;
}

// Shows the "new class" / "new subject" fields when picked. onChange runs when
// the choice is complete (a listed choice, or a new name typed in).
function wirePlacePicker(box, onChange) {
  const sel = $("select[name=place]", box);
  sel.addEventListener("change", () => {
    let shown = null;
    $$(".place-new", box).forEach((d) => {
      d.hidden = d.dataset.for !== sel.value;
      if (!d.hidden) shown = d;
    });
    if (shown) setTimeout(() => $("input", shown).focus());
    else onChange?.();
  });
  $$(".place-new input", box).forEach((inp) => inp.addEventListener("change", () => onChange?.()));
}

// The picked place: { course, subject, classSubject }. Throws if a new class
// or subject was chosen but not named.
function readPlace(box) {
  const v = $("select[name=place]", box).value;
  const field = (n) => $(`input[name=${n}]`, box);
  if (v === "+class" || v === "+subject") {
    const input = field(v === "+class" ? "newClass" : "newSubject");
    const name = input.value.trim();
    if (!name) {
      input.focus();
      throw new Error(`Type a name for the new ${v === "+class" ? "class" : "subject"} first.`);
    }
    return v === "+class"
      ? { course: name, subject: "", classSubject: field("newClassSubject").value.trim() }
      : { course: "", subject: name, classSubject: "" };
  }
  if (v.startsWith("c:")) return { course: v.slice(2), subject: "", classSubject: "" };
  if (v.startsWith("s:")) return { course: "", subject: v.slice(2), classSubject: "" };
  return { course: "", subject: "", classSubject: "" };
}

// After saving an item into a brand-new class that was given a subject.
async function applyClassSubject(place) {
  if (place.course && place.classSubject) {
    await api("PUT", "/api/courses/subject", { course: place.course, subject: place.classSubject }).catch((err) => toast(err.message));
  }
}

// "Attach to…" on unlisted notes and slides.
const attachDialog = $("#attach-dialog");
async function attachItem(type, id) {
  await loadPlaces();
  const item = await api("GET", `/api/${type === "note" ? "notes" : "slides"}/` + encodeURIComponent(id));
  $("#attach-title").textContent = item.title;
  const box = $("#attach-place");
  box.innerHTML = placePicker("", "", { label: "Attach to", unlisted: false });
  wirePlacePicker(box);
  $("#attach-error").textContent = "";
  const form = $("#attach-form");
  form.onsubmit = async (e) => {
    e.preventDefault();
    let place;
    try {
      place = readPlace(box);
      if (!place.course && !place.subject) throw new Error("Pick a class or subject.");
      const common = { title: item.title, course: place.course, subject: place.subject, tags: item.tags || [], class_date: item.class_date };
      if (type === "note") await api("PUT", "/api/notes/" + encodeURIComponent(id), { ...common, body: item.body });
      else await api("PUT", "/api/slides/" + encodeURIComponent(id), { ...common, comment: item.comment || "" });
      await applyClassSubject(place);
    } catch (err) {
      $("#attach-error").textContent = err.message;
      return;
    }
    attachDialog.close();
    toast(`Attached "${item.title}" to ${placeLabel(place.course, place.subject)}`);
    route();
  };
  attachDialog.showModal();
  $("select[name=place]", box).focus();
}
$("#attach-cancel").addEventListener("click", () => attachDialog.close());
document.addEventListener("click", (e) => {
  const b = e.target.closest("[data-attach]");
  if (!b) return;
  e.preventDefault();
  attachItem(b.dataset.attach, b.dataset.id).catch((err) => toast(err.message));
});

// ---------------------------------------------------------------------------
// Notes

const courseChip = (c) => (c ? html`<span class="chip course">${c}</span>` : "");
// Class, subject (for items attached to a whole subject) or "Unlisted".
const placeChip = (it) => it.course
  ? courseChip(it.course)
  : it.subject
    ? html`<span class="chip course subject" title="Whole subject">${it.subject}</span>`
    : '<span class="chip unlisted">Unlisted</span>';
// Unlisted cards get an "Attach to…" button beside the link.
const withAttach = (it, type, card) => (it.course || it.subject)
  ? card
  : html`<div class="card-wrap">${raw(card)}<button type="button" class="attach small" data-attach="${type}" data-id="${it.id}">Attach to…</button></div>`;
const tagChips = (tags) => (tags || []).map((t) => html`<span class="chip">#${t}</span>`).join("");

const noteCard = (n) => withAttach(n, "note", html`
  <a class="card" href="${link("notes/" + n.id, { ...scope() })}">
    <div class="title">${n.title}</div>
    <div class="meta"><span class="badge">note</span>${raw(classDateChip(n.class_date))}${raw(placeChip(n))}${raw(tagChips(n.tags))}<span>Edited ${fmtDate(n.updated)}</span></div>
    ${n.body ? raw(html`<div class="excerpt">${n.body.slice(0, 300)}</div>`) : ""}
  </a>`);

const slideCard = (s) => withAttach(s, "slide", html`
  <a class="card" href="${link("slides/" + s.id, { ...scope() })}">
    <div class="title">${s.title}</div>
    <div class="meta"><span class="badge">${s.kind}</span>${raw(classDateChip(s.class_date))}${raw(placeChip(s))}${raw(tagChips(s.tags))}
      <span>${s.page_count} ${s.kind === "pdf" ? "pages" : "slides"}${s.page_notes?.length ? ` · ${s.page_notes.length} page note${s.page_notes.length > 1 ? "s" : ""}` : ""} · ${fmtSize(s.size)} · Added ${fmtDate(s.created)}</span></div>
    ${s.comment ? raw(html`<div class="excerpt">${s.comment}</div>`) : ""}
  </a>`);

const TYPE_LABELS = { all: "All", notes: "Notes", slides: "Slides", "slide-notes": "Slide notes", vocab: "Vocab", flashcards: "Flashcards" };

// Tab counts for a page's notes and slides.
const libraryCounts = (notes, slides) => ({
  all: notes.length + slides.length, notes: notes.length, slides: slides.length,
  "slide-notes": slides.reduce((n, s) => n + (s.page_notes?.length || 0), 0),
});

// Heading, subject editor and the All / Notes / Slides / Vocab tabs.
function libraryHead(type, counts, courses) {
  return html`
    <div class="list-head">
      <h2>${currentCourse || currentSubject || (currentUnlisted ? "Unlisted" : "All courses")}</h2>
      ${raw(scopeDetails(courses))}
      <span class="spacer"></span>
      <a class="button primary" href="${link("notes/new", { ...scope() })}">New note</a>
    </div>
    <nav class="type-tabs" aria-label="Show">
      ${Object.entries(TYPE_LABELS).filter(([t]) => !currentUnlisted || !["vocab", "flashcards"].includes(t)).map(([t, label]) => raw(html`
        <a href="${link(t, { ...scope() })}" class="${t === type ? "active" : ""}">${label}${counts[t] != null ? raw(html` <span class="count">${counts[t]}</span>`) : ""}</a>`))}
    </nav>`;
}

const FIRST_CARDS = 200, MORE_CARDS = 400;

// One list for a course (or all courses): notes and slides together, with
// tabs to narrow it to just notes or just slides.
async function listLibrary(type) {
  const q = scopeQuery();
  const [notes, slides, courses] = await Promise.all([
    api("GET", "/api/notes" + q + (q ? "&" : "?") + "brief=1"), api("GET", "/api/slides" + q), api("GET", "/api/courses"),
  ]);
  const counts = libraryCounts(notes, slides);
  let items = [];
  if (type !== "slides") items.push(...notes.map((n) => ({ when: n.updated, card: noteCard(n) })));
  if (type !== "notes") items.push(...slides.map((s) => ({ when: s.updated, card: slideCard(s) })));
  items.sort((a, b) => new Date(b.when) - new Date(a.when));

  const empty = {
    all: "Nothing here yet. Write a note, or drop slides or Markdown files above.",
    notes: "No notes here yet. Click <b>New note</b>, or drop a Markdown (.md) file above.",
    slides: "No slides here yet. Drop the PDF or PowerPoint files your lecturers send you above.",
  }[type];

  $("#main").innerHTML = html`
    ${raw(libraryHead(type, counts, courses))}
    <form class="dropzone" id="upload">
      <div><b>Drop PDF, PowerPoint (.pptx) or Markdown (.md) files here</b> or <label class="browse">browse<input type="file" name="file" accept=".pdf,.pptx,.md,.markdown" multiple hidden></label></div>
      <div class="hint">After dropping, you'll pick the title, course and tags. Slides are encrypted and their text is indexed for search; Markdown files become editable notes.</div>
      <p class="status" id="upload-status"></p>
    </form>
    ${items.length
      ? raw(`<div class="cards" id="cards">${items.slice(0, FIRST_CARDS).map((i) => i.card).join("")}</div>`)
      : raw(`<div class="empty">${empty}</div>`)}
    <p class="more-cards" id="more-cards" hidden><button type="button" class="button"></button></p>`;
  // Thousands of notes: show the newest first, the rest on request.
  let shown = FIRST_CARDS;
  const more = $("#more-cards");
  const showMore = () => {
    more.hidden = shown >= items.length;
    $("button", more).textContent = `Show ${Math.min(MORE_CARDS, items.length - shown)} more (${items.length - shown} older)`;
  };
  $("button", more).addEventListener("click", () => {
    $("#cards").insertAdjacentHTML("beforeend", items.slice(shown, shown + MORE_CARDS).map((i) => i.card).join(""));
    shown += MORE_CARDS;
    showMore();
  });
  showMore();

  wireUpload($("#upload"), type);
  wireSubjectEditor();
}

// Under the heading: the subject editor for a course, or the course list of a subject.
function scopeDetails(courses) {
  if (currentUnlisted) {
    return html`<p class="hint scope-hint">Notes and slides without a class or subject. Use <b>Attach to…</b> to file one.</p>`;
  }
  if (currentCourse) {
    const c = courses.find((x) => x.name.toLowerCase() === currentCourse.toLowerCase());
    return html`<form id="subject-form" class="subject-edit">
      <label>Subject <input name="subject" list="subject-options" maxlength="80" value="${c?.subject || ""}" placeholder="none, e.g. Business" autocomplete="off"></label>
    </form>`;
  }
  if (currentSubject) {
    const inSubject = courses.filter((c) => (c.subject || "").toLowerCase() === currentSubject.toLowerCase());
    return html`<div class="subject-courses">${raw(inSubject.map((c) => html`<a class="chip course" href="${link("all", { course: c.name })}">${c.name}</a>`).join(" "))}</div>`;
  }
  return "";
}

function wireSubjectEditor() {
  const form = $("#subject-form");
  if (!form) return;
  const input = form.elements.subject;
  let saved = input.value;
  const save = async () => {
    const subject = input.value.trim();
    if (subject === saved) return;
    try {
      const res = await api("PUT", "/api/courses/subject", { course: currentCourse, subject });
      saved = input.value = res.subject || "";
      toast(saved ? `${currentCourse} is now under ${saved}` : `Removed subject from ${currentCourse}`);
      loadCourses();
    } catch (err) {
      toast(err.message);
    }
  };
  input.addEventListener("change", save);
  form.addEventListener("submit", (e) => { e.preventDefault(); input.blur(); save(); });
}

// ---------------------------------------------------------------------------
// Vocab: terms found automatically in the notes and slides in scope, plus the
// student's own stars, definitions, hidden terms and added terms (per course).

let vocabStarredOnly = false;
let vocabFilter = "";

// Which courses a change to a term applies to: the course being viewed, or
// every course the term is used in (subject / all-courses pages).
const vocabTargets = (t) => (currentCourse ? [currentCourse] : t.courses?.length ? t.courses : []);

async function saveVocab(courses, body) {
  if (!courses.length) throw new Error("This term isn't in any course yet.");
  return api("PUT", "/api/vocab/term", { courses, ...body });
}

// Search query for a term: phrases in quotes.
const vocabQuery = (t) => (t.key.includes(" ") ? `"${t.term}"` : t.term);

// Link to a note or slide page that shows the term (v=) at the top.
function vocabPlaceHref(p, t) {
  if (p.type === "note") return link("notes/" + p.id, { ...scope(), v: t.term });
  return link("slides/" + p.id, { ...scope(), q: vocabQuery(t), p: p.pages?.[0], v: t.term });
}

async function listVocab(sort) {
  const q = scopeQuery();
  const sep = q ? "&" : "?";
  const [counts, courses, data] = await Promise.all([
    api("GET", "/api/counts" + q), api("GET", "/api/courses"),
    api("GET", "/api/vocab" + q + sep + "sort=" + encodeURIComponent(sort)),
  ]);
  // Where a typed-in word goes: on a course page, that course; elsewhere the
  // student picks a subject (= all its classes) or one class. No default.
  await loadPlaces();
  const subjectNames = allSubjects();
  const subjectOf = (name) => courses.find((c) => sameName(c.name, name))?.subject ||
    subjectNames.find((sub) => sameName(sub, name)) || "";
  const addSubjects = {}; // subject -> its classes in scope
  const loose = []; // classes without a subject
  for (const c of data.courses) {
    const sub = subjectOf(c);
    if (sub) (addSubjects[sub] ||= []).push(c);
    else loose.push(c);
  }
  const addCourse = currentCourse
    ? ""
    : data.courses.length
      ? html`<select name="target" required aria-label="Course or subject for the new word">
          <option value="" disabled selected>Course or subject…</option>
          ${raw(Object.keys(addSubjects).sort((a, b) => a.localeCompare(b)).map((sub) => html`
            <optgroup label="${sub}">
              <option value="${"s:" + sub}">All ${sub} classes${addSubjects[sub].filter((c) => !sameName(c, sub)).length > 1 ? ` (${addSubjects[sub].filter((c) => !sameName(c, sub)).length})` : ""}</option>
              ${raw(addSubjects[sub].map((c) => html`<option value="${"c:" + c}">${sameName(c, sub) ? `${sub} notes (whole subject)` : c}</option>`).join(""))}
            </optgroup>`).join(""))}
          ${loose.length ? raw(html`<optgroup label="${Object.keys(addSubjects).length ? "Other classes" : "Classes"}">
            ${raw(loose.map((c) => html`<option value="${"c:" + c}">${c}</option>`).join(""))}
          </optgroup>`) : ""}
        </select>`
      : null; // nowhere to add a term

  $("#main").innerHTML = html`
    ${raw(libraryHead("vocab", counts, courses))}
    <div class="vocab-bar">
      <div class="seg" role="group" aria-label="Sort">
        <a href="${link("vocab", { ...scope() })}" class="${sort !== "common" ? "active" : ""}" title="Terms specific to this course, in headings, or defined">Important</a>
        <a href="${link("vocab", { ...scope(), sort: "common" })}" class="${sort === "common" ? "active" : ""}">Most common</a>
      </div>
      <label class="check"><input type="checkbox" id="vocab-starred" ${vocabStarredOnly ? "checked" : ""}> Starred only</label>
      <input type="search" id="vocab-filter" placeholder="Filter terms" value="${vocabFilter}" autocomplete="off">
      <a class="button" href="${link("flashcards", { ...scope() })}" title="Study starred terms as flashcards">Study flashcards</a>
    </div>
    ${addCourse !== null ? raw(html`<form id="vocab-add" class="vocab-add">
      <span class="vt-label">Add your own word</span>
      <input name="term" maxlength="100" placeholder="Word or phrase" autocomplete="off" required>
      <input name="definition" maxlength="2000" placeholder="Definition (optional)" autocomplete="off">
      ${raw(addCourse)}
      <button type="submit" class="primary">Add</button></form>`) : ""}
    ${currentCourse ? "" : raw(html`<p class="hint">Stars, definitions and hidden terms apply to every course a term is used in.</p>`)}
    <ul class="vocab-list" id="vocab-list"></ul>
    ${data.hidden.length ? raw(html`<details class="vocab-hidden"><summary>Hidden terms (${data.hidden.length})</summary>
      <ul>${raw(data.hidden.map((h, i) => html`<li><span>${h.term}</span> <button type="button" class="link" data-unhide="${i}">Unhide</button></li>`).join(""))}</ul>
      </details>`) : ""}`;

  const render = () => {
    const f = vocabFilter.trim().toLowerCase();
    const shown = data.terms.filter((t) => (!vocabStarredOnly || t.starred) &&
      (!f || t.key.includes(f) || (t.definition || "").toLowerCase().includes(f)));
    $("#vocab-list").innerHTML = shown.length
      ? shown.map((t) => vocabRow(t)).join("")
      : html`<li class="empty">${data.terms.length
          ? "No terms match."
          : "No vocab yet. Terms show up here once a word or phrase is used at least twice in your notes or slides."}</li>`;
  };
  render();

  $("#vocab-starred").addEventListener("change", (e) => { vocabStarredOnly = e.target.checked; render(); });
  $("#vocab-filter").addEventListener("input", (e) => { vocabFilter = e.target.value; render(); });

  const save = async (courses, body, msg) => {
    try {
      await saveVocab(courses, body);
      if (msg) toast(msg);
      await listVocab(sort);
    } catch (err) {
      toast(err.message);
    }
  };
  $("#vocab-add")?.addEventListener("submit", (e) => {
    e.preventDefault();
    const f = e.target.elements;
    const term = f.term.value.trim();
    const definition = f.definition.value.trim();
    let targets = [currentCourse], label = currentCourse;
    if (!currentCourse) {
      const v = f.target.value;
      if (!v) return void f.target.focus(); // "required" also stops this; belt and braces
      label = v.slice(2);
      targets = v.startsWith("s:") ? addSubjects[label] : [label];
    }
    if (term) save(targets, { term, add: true, ...(definition ? { definition } : {}) }, `Added "${term}" to ${label}`);
  });
  $$("[data-unhide]").forEach((b) => b.addEventListener("click", () => {
    const h = data.hidden[b.dataset.unhide];
    save(currentCourse ? [currentCourse] : h.courses, { term: h.term, hidden: false });
  }));

  $("#vocab-list").addEventListener("click", (e) => {
    const btn = e.target.closest("button[data-act]");
    if (!btn) return;
    const row = btn.closest(".vocab-term");
    const t = data.terms.find((x) => x.key === row.dataset.key);
    const targets = vocabTargets(t);
    switch (btn.dataset.act) {
      case "star": return save(targets, { term: t.term, starred: !t.starred });
      case "hide": return save(targets, { term: t.term, hidden: true }, `Hid "${t.term}" (see Hidden terms below)`);
      case "remove":
        if (!confirm(`Delete "${t.term}" and your definition of it? (Use Hide instead if you might want it back.)`)) return;
        return save(targets, { term: t.term, remove: true }, `Deleted "${t.term}"`);
      case "delete":
        if (!confirm(`Delete "${t.term}" from Vocab? It won't be suggested again. (Use Hide instead if you might want it back.)`)) return;
        return save(targets, { term: t.term, deleted: true }, `Deleted "${t.term}"`);
      case "edit": {
        const box = $(".vt-text", row);
        box.innerHTML = definitionForm(t);
        const form = $("form", box);
        form.elements.def.focus();
        $("[data-cancel]", form).addEventListener("click", render);
        form.addEventListener("submit", (ev) => { ev.preventDefault(); save(targets, { term: t.term, definition: form.elements.def.value }); });
      }
    }
  });
}

// The definition editor, pre-filled with the student's own definition or the
// one found in their notes.
function definitionForm(t) {
  const start = t.definition || (t.defined ? t.context : "");
  return html`<form class="vt-edit">
    <textarea name="def" maxlength="2000" rows="3" placeholder="Your definition of ${t.term}">${start}</textarea>
    <div class="row"><button type="submit" class="primary">Save definition</button><button type="button" data-cancel>Cancel</button>
    ${t.definition ? raw('<span class="hint">Save it empty to remove your definition.</span>') : ""}</div></form>`;
}

// What a term means / where it's used: the student's definition, a definition
// found in their notes, or a sentence that uses it — with a link to its page.
function vocabText(t) {
  const src = t.source ? html` <a class="vt-src" href="${vocabPlaceHref(t.source, t)}">— ${t.source.title}${t.source.pages?.length ? (t.source.type === "slide" ? ", p. " : "") + t.source.pages[0] : ""}</a>` : "";
  if (t.definition) {
    return html`<p class="vt-def"><span class="vt-label">Your definition</span>${t.definition}</p>`;
  }
  if (t.defined) {
    return html`<p class="vt-def"><span class="vt-label">Definition from your ${t.source?.type === "note" ? "notes" : "slides"}</span>${raw(highlight(t.context, [t.term]))}${raw(src)}</p>`;
  }
  if (t.context) {
    return html`<p class="vt-context"><span class="vt-label">Used in</span>${raw(highlight(t.context, [t.term]))}${raw(src)}</p>`;
  }
  return html`<p class="muted">Not found in the notes or slides here yet.</p>`;
}

function vocabRow(t) {
  const targets = vocabTargets(t);
  const where = targets.length > 1 ? ` (in ${targets.join(", ")})` : "";
  const placeLink = (p) => {
    const unit = p.pages?.length > 1 ? "pp." : "p.";
    return html`<a href="${vocabPlaceHref(p, t)}">${p.title}${p.type === "slide" && p.pages?.length ? raw(html` <span class="muted">${unit} ${p.pages.slice(0, 5).join(", ")}${p.pages.length > 5 ? "…" : ""}</span>`) : ""}</a>`;
  };
  return html`
    <li class="vocab-term ${t.starred ? "starred" : ""}" data-key="${t.key}">
      <button type="button" class="star" data-act="star" aria-pressed="${t.starred ? "true" : "false"}" title="${(t.starred ? "Unstar" : "Star") + where}">${t.starred ? "★" : "☆"}</button>
      <div class="vt-main">
        <div class="vt-head">
          <a class="vt-name" href="${link("search", { q: vocabQuery(t), ...scope() })}" title="Search for this term">${t.term}</a>
          ${t.count ? raw(html`<span class="count" title="Times used">${t.count}×</span>`) : ""}
          ${t.custom ? raw('<span class="badge">added</span>') : ""}
          ${!currentCourse && t.courses?.length ? raw(html`<span class="vt-courses">${t.courses.join(" · ")}</span>`) : ""}
          <span class="spacer"></span>
          <span class="vt-actions">
            <button type="button" class="link" data-act="edit" title="${"Your own definition" + where}">${t.definition || t.defined ? "Edit definition" : "Write definition"}</button>
            <button type="button" class="link" data-act="hide" title="${"Hide for now; bring it back from Hidden terms" + where}">Hide</button>
            ${t.custom
              ? raw('<button type="button" class="link danger" data-act="remove" title="Delete this word you added">Delete</button>')
              : raw(html`<button type="button" class="link danger" data-act="delete" title="${"Not a vocab word: remove it for good" + where}">Delete</button>`)}
          </span>
        </div>
        <div class="vt-text">${raw(vocabText(t))}</div>
        ${t.places?.length ? raw(html`<div class="vt-places"><span class="vt-label">Appears in</span>${raw(t.places.map(placeLink).join(" · "))}</div>`) : ""}
      </div>
    </li>`;
}

// ---------------------------------------------------------------------------
// Flashcards: starred Vocab terms (or every term with a definition) as cards.
// Spaced repetition with Leitner boxes: "Got it" makes a card wait longer
// each time (1, 3, 7, 14, 30, 60 days); "Missed it" brings it back today.

let studyKeys = null; // keydown handler while studying; removed on route change
const FC_REVERSE = "neocortex.flashcards.reverse";

function stopStudyKeys() {
  if (studyKeys) document.removeEventListener("keydown", studyKeys);
  studyKeys = null;
}

const fcDays = (from, to) => Math.round((new Date(to + "T00:00") - new Date(from + "T00:00")) / 86400000);
function fcWhen(c, today) {
  if (!c.state) return "New";
  if (c.due_now) return c.state.box === 0 ? "Learning" : "Due today";
  const d = fcDays(today, c.state.due);
  return d === 1 ? "Tomorrow" : `In ${d} days`;
}
const plural = (n, one, many = one + "s") => `${n} ${n === 1 ? one : many}`;

// Blank out the term in a definition shown before the term (Definition first).
function maskTerm(text, term) {
  const words = term.split(/\s+/).filter(Boolean).map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  if (!words.length) return text;
  return text.replace(new RegExp(`(?<![\\p{L}\\p{N}])${words.join("\\s+")}(?:e?s)?(?![\\p{L}\\p{N}])`, "giu"), "_____");
}

async function listFlashcards(params) {
  const set = params.get("set") === "all" ? "all" : "";
  const from = params.get("from") || "", to = params.get("to") || "";
  const opts = { ...(set ? { set } : {}), ...(from ? { from } : {}), ...(to ? { to } : {}) };
  const q = scopeQuery();
  const [tabCounts, courses, data] = await Promise.all([
    api("GET", "/api/counts" + q), api("GET", "/api/courses"),
    api("GET", "/api/flashcards?" + new URLSearchParams({ ...scope(), ...opts })),
  ]);
  const counts = { ...tabCounts, flashcards: data.cards.length };
  const here = (p) => link("flashcards", { ...scope(), ...opts, ...p });
  const bar = html`
    <div class="vocab-bar fc-bar">
      <div class="seg" role="group" aria-label="Which terms">
        <a href="${here({ set: "" })}" class="${!set ? "active" : ""}" title="Starred and added Vocab terms">Starred terms</a>
        <a href="${here({ set: "all" })}" class="${set ? "active" : ""}" title="Every Vocab term that has a definition">All with definitions</a>
      </div>
      <form id="fc-dates" class="fc-dates">
        <label>Class dates <input type="date" name="from" value="${from}" aria-label="From class date"></label>
        <label>to <input type="date" name="to" value="${to}" aria-label="To class date"></label>
        ${from || to ? raw(html`<a href="${here({ from: "", to: "" })}">Clear</a>`) : ""}
      </form>
      <label class="check" title="Show the definition and recall the term"><input type="checkbox" id="fc-reverse" ${localStorage.getItem(FC_REVERSE) === "1" ? "checked" : ""}> Definition first</label>
    </div>`;
  const wireBar = () => {
    const dates = $("#fc-dates");
    dates.addEventListener("change", () => {
      const f = dates.elements;
      location.hash = here({ from: f.from.value, to: f.to.value });
    });
    dates.addEventListener("submit", (e) => e.preventDefault());
    $("#fc-reverse").addEventListener("change", (e) => localStorage.setItem(FC_REVERSE, e.target.checked ? "1" : "0"));
  };

  // All courses: one class (or subject) at a time, picked here.
  if (!currentCourse && !currentSubject) {
    await loadPlaces();
    $("#main").innerHTML = html`${raw(libraryHead("flashcards", counts, courses))}${raw(bar)}${raw(flashcardPicker(courses, data, opts))}`;
    wireBar();
    return;
  }

  const due = data.cards.filter((c) => c.due_now);
  const fresh = due.filter((c) => !c.state).length;
  const next = data.cards.find((c) => !c.due_now);
  const ranged = from || to;

  let start;
  if (!data.cards.length) {
    start = set
      ? html`<p>No Vocab terms with a definition ${ranged ? "in these class dates" : "here"} yet.</p>`
      : html`<p>No flashcards ${ranged ? "in these class dates" : "here"} yet. Star terms in <a href="${link("vocab", { ...scope() })}">Vocab</a> (☆), or add your own words with a definition, and they become cards.</p>
          ${raw(html`<p class="muted">Or switch to <a href="${here({ set: "all" })}">All with definitions</a> to study every Vocab term that has one.</p>`)}`;
  } else if (due.length) {
    start = html`<div class="fc-count"><b>${plural(due.length, "card")} to study</b>
        <span class="muted">${[fresh ? `${fresh} new` : "", due.length - fresh ? `${due.length - fresh} to review` : ""].filter(Boolean).join(", ")}</span></div>
      <button type="button" class="primary" data-study="due">Study now</button>
      ${due.length < data.cards.length ? raw(html`<button type="button" data-study="all" title="Practice doesn't change when cards come back">Practice all ${data.cards.length}</button>`) : ""}`;
  } else {
    start = html`<div class="fc-count"><b>All caught up.</b> <span class="muted">Next card: ${fcWhen(next, data.today).toLowerCase()}.</span></div>
      <button type="button" data-study="all">Practice all ${data.cards.length} anyway</button>
      <span class="hint">Practice doesn't change when cards come back.</span>`;
  }

  $("#main").innerHTML = html`
    ${raw(libraryHead("flashcards", counts, courses))}
    ${raw(bar)}
    <section class="fc-start">${raw(start)}</section>
    ${data.no_definition.length ? raw(html`<p class="hint">${plural(data.no_definition.length, "starred term has", "starred terms have")} no definition yet, so ${data.no_definition.length === 1 ? "it isn't a card" : "they aren't cards"}: ${data.no_definition.slice(0, 8).join(", ")}${data.no_definition.length > 8 ? "…" : ""}. <a href="${link("vocab", { ...scope() })}">Add definitions in Vocab</a></p>`) : ""}
    ${data.cards.length ? raw(html`
      <div class="fc-deck-head"><h3>In this deck</h3><span class="spacer"></span>
        ${data.cards.some((c) => c.state) ? raw('<button type="button" class="link danger" id="fc-reset">Reset progress</button>') : ""}</div>
      <ul class="fc-deck">${data.cards.map((c) => raw(html`
        <li><span class="fc-term">${c.term}</span><span class="fc-def">${c.definition}</span>
          <span class="fc-when ${c.due_now ? "due" : ""}" title="${c.state ? `Reviewed ${plural(c.state.reviews, "time")}, missed ${plural(c.state.lapses, "time")}` : "Not studied yet"}">${fcWhen(c, data.today)}</span></li>`))}</ul>`) : ""}`;

  wireBar();
  $$("[data-study]").forEach((b) => b.addEventListener("click", () => {
    const practice = b.dataset.study === "all";
    studyCards(practice ? data.cards.slice() : due, practice);
  }));
  $("#fc-reset")?.addEventListener("click", async () => {
    if (!confirm(`Reset progress for these ${data.cards.length} cards? They'll all be new again.`)) return;
    try {
      await api("POST", "/api/flashcards/reset", { terms: data.cards.map((c) => c.term) });
      toast("Progress reset");
      route();
    } catch (err) { toast(err.message); }
  });
}

// The class picker shown on All courses: each class (grouped by subject, with
// a "whole subject" choice) and how many of its cards are due.
function flashcardPicker(courses, data, opts) {
  if (!courses.length && !places.subjects.length) {
    return html`<section class="fc-start"><p>Flashcards are studied one class at a time. Set a course on your notes or slides, then star terms in its Vocab.</p></section>`;
  }
  const stats = new Map(); // lower-cased course -> {cards, due}
  for (const c of data.cards) {
    for (const name of c.courses || []) {
      const k = name.toLowerCase();
      const st = stats.get(k) || { cards: 0, due: 0 };
      st.cards++;
      if (c.due_now) st.due++;
      stats.set(k, st);
    }
  }
  const to = (p) => link("flashcards", { ...opts, ...p });
  const item = (c, target = { course: c.name }) => {
    const st = stats.get(c.name.toLowerCase()) || { cards: 0, due: 0 };
    const label = st.cards
      ? (st.due ? `${st.due} to study · ` : "All caught up · ") + plural(st.cards, "card")
      : "No cards yet";
    return html`<a class="fc-pick-item ${st.cards ? "" : "no-cards"}" href="${to(target)}">
      <b>${c.name}</b><span class="${st.due ? "due" : "muted"}">${label}</span></a>`;
  };
  const bySubject = new Map(), loose = [];
  for (const c of courses) {
    if (!c.subject) { loose.push(c); continue; }
    if (!bySubject.has(c.subject)) bySubject.set(c.subject, []);
    bySubject.get(c.subject).push(c);
  }
  // Subjects with notes or slides of their own (not in a class).
  const own = new Set(places.subjects.map((x) => x.name.toLowerCase()));
  for (const x of places.subjects) {
    if (![...bySubject.keys()].some((k) => sameName(k, x.name))) bySubject.set(x.name, []);
  }
  const groups = [...bySubject.keys()].sort((a, b) => a.localeCompare(b)).map((sub) => {
    const list = bySubject.get(sub);
    const whole = list.length > 1 || (own.has(sub.toLowerCase()) && list.length);
    const ownItem = own.has(sub.toLowerCase()) && !list.length ? raw(item({ name: sub }, { subject: sub })) : "";
    return html`<div class="fc-pick-group">
      <div class="fc-pick-subject"><h4>${sub}</h4>${whole ? raw(html`<a href="${to({ subject: sub })}">Study all of ${sub} together</a>`) : ""}</div>
      <div class="fc-pick-grid">${ownItem}${list.map((c) => raw(item(c)))}</div></div>`;
  });
  if (loose.length) {
    groups.push(html`<div class="fc-pick-group">${bySubject.size ? raw('<div class="fc-pick-subject"><h4>Other classes</h4></div>') : ""}
      <div class="fc-pick-grid">${loose.map((c) => raw(item(c)))}</div></div>`);
  }
  return html`<section class="fc-pick"><h3>Pick a class to study</h3>${raw(groups.join(""))}</section>`;
}

// One study session. Missed cards come back a few cards later, until each
// card has been answered right once.
function studyCards(cards, practice) {
  stopStudyKeys();
  const queue = cards.slice();
  const total = queue.length;
  const missed = new Set();
  let done = 0, flipped = false;
  let saving = Promise.resolve();
  const reverse = localStorage.getItem(FC_REVERSE) === "1";
  const main = $("#main");
  window.scrollTo(0, 0);

  const quit = () => { stopStudyKeys(); route(); };

  const face = (c) => {
    const def = c.sentence ? raw(highlight(c.definition, [c.term])) : c.definition;
    const label = c.yours ? "Your definition" : `From your ${c.source?.type === "note" ? "notes" : "slides"}`;
    const src = c.source ? raw(html` · <a href="${vocabPlaceHref(c.source, c)}" data-leave>${c.source.title}${c.source.type === "slide" && c.source.pages?.length ? ", p. " + c.source.pages[0] : ""}</a>`) : "";
    const meta = html`<span class="fc-meta">${label}${src}${c.courses?.length ? raw(html` · ${c.courses.join(", ")}`) : ""}</span>`;
    if (!flipped) {
      return reverse
        ? html`<span class="fc-side">Definition</span><span class="fc-text">${maskTerm(c.definition, c.term)}</span><span class="fc-hint">What's the term? Click or press Space to flip</span>`
        : html`<span class="fc-side">Term</span><span class="fc-word">${c.term}</span><span class="fc-hint">Click or press Space to flip</span>`;
    }
    return reverse
      ? html`<span class="fc-side">Term</span><span class="fc-word">${c.term}</span><span class="fc-text small">${def}</span>${raw(meta)}`
      : html`<span class="fc-side">${c.term}</span><span class="fc-text">${def}</span>${raw(meta)}`;
  };

  const show = () => {
    if (!queue.length) return finish();
    const c = queue[0];
    main.innerHTML = html`
      <div class="fc-study">
        <div class="fc-top"><button type="button" class="link" data-quit>← End session</button><span class="spacer"></span>
          <span class="muted">${practice ? "Practice · " : ""}${done} of ${total} done${missed.size ? ` · ${missed.size} missed` : ""}</span></div>
        <progress value="${done}" max="${total}" aria-label="Session progress"></progress>
        <div class="fc-card ${flipped ? "flipped" : ""}" role="button" tabindex="0" aria-label="${flipped ? "Card back" : "Flip card"}" aria-live="polite">${raw(face(c))}</div>
        <div class="fc-answer" ${flipped ? "" : "hidden"}>
          <button type="button" class="fc-missed" data-answer="0">Missed it <kbd>1</kbd></button>
          <button type="button" class="primary" data-answer="1">Got it <kbd>2</kbd></button>
        </div>
        ${flipped ? "" : raw('<p class="hint center">Say or think the answer first, then flip.</p>')}
      </div>`;
    $("[data-quit]", main).addEventListener("click", quit);
    $(".fc-card", main).addEventListener("click", (e) => {
      if (e.target.closest("[data-leave]")) return stopStudyKeys();
      if (!flipped) flip();
    });
    $$("[data-answer]", main).forEach((b) => b.addEventListener("click", () => answer(b.dataset.answer === "1")));
    // Focus stays on the card, so Space never presses an answer button by accident.
    $(".fc-card", main).focus({ preventScroll: true });
  };

  const flip = () => { flipped = true; show(); };

  const answer = (got) => {
    const c = queue.shift();
    if (!practice) {
      saving = saving.then(() => api("POST", "/api/flashcards/review", { term: c.term, got })).catch((err) => toast(err.message));
    }
    if (got) done++;
    else {
      missed.add(c.key);
      queue.splice(Math.min(3, queue.length), 0, c);
    }
    flipped = false;
    show();
  };

  const finish = () => {
    stopStudyKeys();
    const right = total - missed.size;
    main.innerHTML = html`
      <div class="fc-study fc-done">
        <h2>Session done</h2>
        <p><b>${plural(total, "card")}</b> · ${right} right first time${missed.size ? ` · ${missed.size} needed another go` : ""}</p>
        <p class="muted">${practice
          ? "That was practice, so when cards come back hasn't changed."
          : missed.size
            ? "Cards you got first time come back in a few days or more; the ones you missed come back tomorrow."
            : "Each card comes back later, a bit further apart each time you get it right."}</p>
        <button type="button" class="primary" data-back>Back to flashcards</button>
      </div>`;
    $("[data-back]", main).addEventListener("click", () => saving.then(route));
    $("[data-back]", main).focus();
  };

  studyKeys = (e) => {
    if (e.repeat || e.ctrlKey || e.metaKey || e.altKey || e.target.closest?.("input, textarea, select")) return;
    if (!flipped && (e.key === " " || e.key === "Enter")) { e.preventDefault(); flip(); }
    else if (flipped && (e.key === "1" || e.key === "ArrowLeft")) { e.preventDefault(); answer(false); }
    else if (flipped && (e.key === "2" || e.key === "ArrowRight")) { e.preventDefault(); answer(true); }
    else if (e.key === "Escape") quit();
  };
  document.addEventListener("keydown", studyKeys);
  show();
}

// On a note or slide page opened from Vocab (v=<term>): the term, its
// definition, a star, and the way back.
async function vocabBanner(term, addCourses = []) {
  const box = $("#vocab-banner");
  if (!box || !term) return;
  const q = scopeQuery();
  const data = await api("GET", "/api/vocab" + q + (q ? "&" : "?") + "sort=important").catch(() => null);
  const key = term.toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean).join(" ");
  const t = data?.terms.find((x) => x.key === key);
  if (!t) {
    // Not in Vocab (search page): offer to add it with a definition.
    if (!data || !addCourses.length) return;
    box.hidden = false;
    box.innerHTML = html`<div class="vt-head"><span class="vt-label">Vocab</span><span>“${term}” isn't in your Vocab.</span>
      <span class="spacer"></span><button type="button" class="link" data-add>+ Add it with a definition</button></div>`;
    $("[data-add]", box).addEventListener("click", () => {
      box.innerHTML = html`<form class="vt-edit"><span class="vt-label">Add to Vocab</span><b>${term}</b>
        ${addCourses.length > 1 ? raw(html`<span class="muted"> (in ${addCourses.join(", ")})</span>`) : ""}
        <textarea name="def" maxlength="2000" rows="2" placeholder="Definition (optional)"></textarea>
        <div class="row"><button type="submit" class="primary">Add to Vocab</button><button type="button" data-cancel>Cancel</button></div></form>`;
      const form = $("form", box);
      form.elements.def.focus();
      $("[data-cancel]", form).addEventListener("click", () => { box.hidden = true; });
      form.addEventListener("submit", async (ev) => {
        ev.preventDefault();
        const definition = form.elements.def.value.trim();
        try {
          await saveVocab(addCourses, { term, add: true, ...(definition ? { definition } : {}) });
          toast(`Added "${term}" to Vocab`);
          const fresh = box.cloneNode(false); // drop old listeners
          box.replaceWith(fresh);
          vocabBanner(term, addCourses);
        } catch (err) { toast(err.message); }
      });
    });
    return;
  }
  const draw = () => {
    box.hidden = false;
    box.innerHTML = html`
      <div class="vt-head">
        <button type="button" class="star" data-act="star" aria-pressed="${t.starred ? "true" : "false"}" title="${t.starred ? "Unstar" : "Star"}">${t.starred ? "★" : "☆"}</button>
        <span class="vt-label">Vocab</span><b class="vt-name">${t.term}</b>
        <span class="spacer"></span>
        <button type="button" class="link" data-act="edit">${t.definition || t.defined ? "Edit definition" : "Write definition"}</button>
        <a href="${link("vocab", { ...scope() })}">Open Vocab</a>
      </div>
      <div class="vt-text">${raw(vocabText(t))}</div>`;
    box.classList.toggle("starred", !!t.starred);
  };
  draw();
  box.addEventListener("click", async (e) => {
    const btn = e.target.closest("button[data-act]");
    if (!btn) return;
    try {
      if (btn.dataset.act === "star") {
        await saveVocab(vocabTargets(t), { term: t.term, starred: !t.starred });
        t.starred = !t.starred;
        draw();
      } else if (btn.dataset.act === "edit") {
        $(".vt-text", box).innerHTML = definitionForm(t);
        const form = $("form", box);
        form.elements.def.focus();
        $("[data-cancel]", form).addEventListener("click", draw);
        form.addEventListener("submit", async (ev) => {
          ev.preventDefault();
          try {
            const res = await saveVocab(vocabTargets(t), { term: t.term, definition: form.elements.def.value });
            t.definition = res.definition || "";
            draw();
            toast("Definition saved");
          } catch (err) { toast(err.message); }
        });
      }
    } catch (err) { toast(err.message); }
  });
}

function wireUpload(form, type) {
  const status = $("#upload-status");
  const upload = async (files) => {
    files = [...files];
    form.file.value = "";
    // 1. Save every file straight away (into the course being viewed), so
    //    nothing is lost if the details window is skipped.
    const items = [];
    for (const [i, file] of files.entries()) {
      status.textContent = `Encrypting and indexing ${file.name} (${i + 1}/${files.length})…`;
      try {
        items.push(isMarkdown(file) ? await saveMarkdown(file) : await saveSlide(file));
      } catch (err) {
        toast(`${file.name}: ${err.message}`);
      }
    }
    status.textContent = "";
    if (!items.length) return;

    // 2. Ask for titles, course, tags and comment in one window.
    const details = await askUploadDetails(items);
    let place = { course: currentCourse, subject: currentCourse ? "" : currentSubject };
    if (details) {
      place = details.place;
      const { course, subject } = place;
      for (const [i, it] of items.entries()) {
        const title = details.titles[i] || it.fallback;
        const class_date = details.dates[i];
        try {
          if (it.type === "slide") {
            await api("PUT", "/api/slides/" + encodeURIComponent(it.id), { title, course, subject, tags: details.tags, comment: details.comment, class_date });
          } else {
            await api("PUT", "/api/notes/" + encodeURIComponent(it.id), { title, course, subject, tags: details.tags, body: it.body, class_date });
          }
        } catch (err) {
          toast(`${it.filename}: ${err.message}`);
        }
      }
      await applyClassSubject(place);
    }

    const ok = items.filter((it) => it.type === "slide").length, notes = items.length - ok;
    const parts = [];
    if (ok) parts.push(`${ok} slide deck${ok > 1 ? "s" : ""}`);
    if (notes) parts.push(`${notes} note${notes > 1 ? "s" : ""}`);
    toast(`Added ${parts.join(" and ")} to ${placeLabel(place.course, place.subject)}`);
    // If the uploads landed somewhere this page wouldn't show, switch to where they are.
    const nextType = (type === "notes" && ok) || (type === "slides" && notes) ? "all" : type;
    const shownHere = !currentCourse && !currentSubject && !currentUnlisted ||
      (currentCourse ? sameName(place.course, currentCourse)
        : currentSubject ? sameName(place.subject, currentSubject) || (place.course && sameName(places.courses.find((c) => sameName(c.name, place.course))?.subject, currentSubject))
          : !place.course && !place.subject);
    if (!shownHere || nextType !== type) location.hash = link(nextType, shownHere ? scope() : placeScope(place.course, place.subject));
    else { listLibrary(type); loadCourses(); }
  };
  form.file.addEventListener("change", () => upload(form.file.files));
  ["dragenter", "dragover"].forEach((ev) => form.addEventListener(ev, (e) => { e.preventDefault(); form.classList.add("over"); }));
  ["dragleave", "drop"].forEach((ev) => form.addEventListener(ev, (e) => { e.preventDefault(); form.classList.remove("over"); }));
  form.addEventListener("drop", (e) => upload(e.dataTransfer.files));
}

async function saveSlide(file) {
  if (file.size > 2 * 1024 ** 3) throw new Error("file is larger than 2 GB");
  const fd = new FormData();
  fd.append("course", currentCourse);
  fd.append("subject", currentCourse ? "" : currentSubject);
  fd.append("class_date", todayISO());
  fd.append("file", file, file.name);
  const saved = await api("POST", "/api/slides", fd);
  return { type: "slide", kind: saved.kind, id: saved.id, filename: file.name, fallback: saved.title, detected: saved.detected_title || "" };
}

async function saveMarkdown(file) {
  if (file.size > 5 << 20) throw new Error("file is larger than 5 MB");
  const body = await file.text();
  const fallback = baseName(file.name);
  const note = await api("POST", "/api/notes", { title: fallback, course: currentCourse, subject: currentCourse ? "" : currentSubject, tags: [], body, class_date: todayISO() });
  return { type: "note", kind: "note", id: note.id, filename: file.name, fallback, detected: markdownTitle(body), body };
}

// ---------------------------------------------------------------------------
// Upload details: shown after files are saved. Lets the student set each
// title (pre-filled with the title found inside the file) and choose the
// course, tags and comment for the whole batch.

const detailsDialog = $("#details-dialog");

// Resolves to { titles, dates, place, tags, comment }, or null if skipped.
async function askUploadDetails(items) {
  await loadPlaces();
  const form = $("#details-form");
  const hasSlides = items.some((it) => it.type === "slide");
  $("#details-heading").textContent = items.length === 1 ? "Details for your upload" : `Details for ${items.length} uploads`;
  $("#details-files").innerHTML = items.map((it, i) => html`
    <div class="detail-row">
      <div class="detail-file"><span class="badge">${it.kind}</span> ${it.filename}</div>
      <div class="detail-fields">
        <label>Title <input name="title-${i}" maxlength="200" value="${it.detected || it.fallback}" autocomplete="off"></label>
        <label title="The day of the class this is from">Class date <input type="date" name="date-${i}" value="${todayISO()}" required></label>
      </div>
      ${it.detected && it.detected !== it.fallback
        ? raw(html`<p class="hint">Title found in the file. <button type="button" class="link" data-i="${i}">Use file name “${it.fallback}” instead</button></p>`)
        : ""}
    </div>`).join("");
  $("#details-course").innerHTML = placePicker(currentCourse, currentCourse ? "" : currentSubject, { label: "Add to" });
  form.elements.tags.value = "";
  form.elements.comment.value = "";
  $("#details-comment").hidden = !hasSlides;
  wirePlacePicker($("#details-course"));

  // Toggle each title between the file's own title and the file name.
  $$("#details-files button.link").forEach((btn) => btn.addEventListener("click", () => {
    const it = items[btn.dataset.i];
    const input = form.elements["title-" + btn.dataset.i];
    const useName = input.value !== it.fallback;
    input.value = useName ? it.fallback : it.detected;
    btn.textContent = useName ? `Use title from the file “${it.detected}”` : `Use file name “${it.fallback}” instead`;
  }));

  return new Promise((resolve) => {
    const finish = (val) => {
      detailsDialog.removeEventListener("close", onClose);
      form.onsubmit = null;
      detailsDialog.close();
      resolve(val);
    };
    const onClose = () => finish(null); // Esc
    detailsDialog.addEventListener("close", onClose);
    $("#details-skip").onclick = () => finish(null);
    form.onsubmit = (e) => {
      e.preventDefault();
      let place;
      try { place = readPlace($("#details-course")); } catch (err) { return void ($("#details-error").textContent = err.message); }
      finish({
        titles: items.map((_, i) => form.elements["title-" + i].value.trim()),
        dates: items.map((_, i) => form.elements["date-" + i].value),
        place,
        tags: splitTags(form.elements.tags.value),
        comment: form.elements.comment.value,
      });
    };
    $("#details-error").textContent = "";
    detailsDialog.showModal();
    form.elements["title-0"].select();
  });
}

const baseName = (name) => name.replace(/\.[^.]+$/, "");
const isMarkdown = (file) => /\.(md|markdown)$/i.test(file.name);

// Title from YAML front matter ("title: ...") or the first level-1 heading.
function markdownTitle(text) {
  const fm = text.match(/^\uFEFF?---\r?\n([\s\S]*?)\r?\n(?:---|\.\.\.)\s*(?:\r?\n|$)/);
  if (fm) {
    const m = fm[1].match(/^title:\s*(.+?)\s*$/m);
    if (m) return m[1].replace(/^(["'])(.*)\1$/, "$2").trim();
  }
  const lines = text.slice(fm ? fm[0].length : 0).split(/\r?\n/);
  let fence = false;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (/^\s*(```|~~~)/.test(line)) { fence = !fence; continue; }
    if (fence) continue;
    const atx = line.match(/^#\s+(.+?)(?:\s+#+)?\s*$/);
    if (atx) return atx[1].trim();
    if (line.trim() && /^=+\s*$/.test(lines[i + 1] || "")) return line.trim(); // setext heading
  }
  return "";
}


async function viewNote(id) {
  const [loaded] = await Promise.all([
    id === "new" ? null : api("GET", "/api/notes/" + encodeURIComponent(id)),
    loadPlaces(),
  ]);
  let note = loaded || { id: "", title: "", course: currentCourse, subject: currentCourse ? "" : currentSubject, tags: [], body: "", class_date: todayISO() };

  $("#main").innerHTML = html`
    <div id="vocab-banner" class="vocab-banner" hidden></div>
    <form class="editor" id="note-form">
      <div class="row">
        <a href="${link("all", { ...scope() })}">← Back to ${scopeLabel()}</a>
        <span class="spacer"></span>
        <span class="status" id="note-status">${note.id ? "Saved " + fmtDate(note.updated) : "Not saved yet"}</span>
        ${note.id ? raw(`<button type="button" class="danger" id="note-delete">Delete</button>`) : ""}
        <button type="submit" class="primary">Save</button>
      </div>
      <input class="title-input" name="title" placeholder="Note title" value="${note.title}" autocomplete="off">
      <div class="fields">
        <div id="note-place">${raw(placePicker(note.course, note.subject))}</div>
        <label title="The day of the class this note is from">Class date <input type="date" name="class_date" value="${note.class_date}" required></label>
        <label>Tags (comma separated) <input name="tags" value="${note.tags.join(", ")}" placeholder="exam, week 3" autocomplete="off"></label>
      </div>
      <textarea class="body" name="body" placeholder="Start writing…">${note.body}</textarea>
    </form>`;

  const form = $("#note-form");
  const status = $("#note-status");
  let dirty = false, saving = null, timer;
  // The place last picked in full (a new class/subject counts once it's named).
  let place = { course: note.course, subject: note.subject || "", classSubject: "" };
  const placeBox = $("#note-place");
  const wirePlace = () => wirePlacePicker(placeBox, () => { dirty = true; clearTimeout(timer); save(); });
  wirePlace();

  const save = async () => {
    if (!dirty) return;
    dirty = false;
    status.textContent = "Saving…";
    let fromNew = false;
    try {
      place = readPlace(placeBox);
      fromNew = $("select[name=place]", placeBox).value.startsWith("+");
    } catch { /* new class/subject not named yet: keep the last one */ }
    const body = { title: form.elements.title.value, course: place.course, subject: place.subject, tags: splitTags(form.tags.value), body: form.body.value, class_date: form.elements.class_date.value };
    try {
      saving = note.id
        ? api("PUT", "/api/notes/" + encodeURIComponent(note.id), body)
        : api("POST", "/api/notes", body);
      const wasNew = !note.id;
      note = await saving;
      status.textContent = "Saved " + fmtDate(note.updated);
      if (fromNew) {
        // A new class or subject was just used: show it as a normal choice.
        await applyClassSubject(place);
        place.classSubject = "";
        await loadPlaces();
        placeBox.innerHTML = placePicker(note.course, note.subject);
        wirePlace();
      }
      if (wasNew) {
        // Swap the URL to the real id without re-rendering the editor.
        history.replaceState(null, "", link("notes/" + note.id, { ...scope() }));
        if (!$("#note-delete")) {
          const del = document.createElement("button");
          del.type = "button"; del.className = "danger"; del.id = "note-delete"; del.textContent = "Delete";
          form.querySelector("button[type=submit]").before(del);
          del.addEventListener("click", onDelete);
        }
      }
      loadCourses();
    } catch (err) {
      dirty = true;
      status.textContent = "Save failed: " + err.message;
    } finally {
      saving = null;
    }
  };

  const onDelete = async () => {
    if (!confirm(`Delete "${note.title}"? This cannot be undone.`)) return;
    await api("DELETE", "/api/notes/" + encodeURIComponent(note.id));
    dirty = false;
    toast("Note deleted");
    location.hash = link("all", { ...scope() });
  };

  form.addEventListener("input", () => {
    dirty = true;
    status.textContent = "Unsaved changes";
    clearTimeout(timer);
    timer = setTimeout(save, 1200); // autosave
  });
  form.elements.class_date.addEventListener("change", () => { dirty = true; clearTimeout(timer); save(); });
  form.addEventListener("submit", (e) => { e.preventDefault(); clearTimeout(timer); save(); });
  form.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "s") { e.preventDefault(); clearTimeout(timer); save(); }
  });
  $("#note-delete")?.addEventListener("click", onDelete);
  if (!note.id) form.elements.title.focus();
  vocabBanner(parseHash().params.get("v"));

  leaveGuard = async () => { clearTimeout(timer); if (saving) await saving.catch(() => {}); await save(); };
}

window.addEventListener("beforeunload", (e) => {
  if ($("#note-status")?.textContent === "Unsaved changes") e.preventDefault();
});

// ---------------------------------------------------------------------------
// Slides

// ---------------------------------------------------------------------------
// Page notes: the student's own note next to one page / slide of a deck.

function pageNoteBox(page, text, unit) {
  if (text == null) {
    return html`<div class="page-note empty" data-page="${page}"><button type="button" class="link" data-add-note>+ Add a note</button></div>`;
  }
  return html`<div class="page-note" data-page="${page}"><span class="vt-label">Your note</span><textarea rows="3" maxlength="20000" aria-label="Your note on ${unit.toLowerCase()} ${page}" placeholder="Your note on this ${unit.toLowerCase()}…">${text}</textarea><span class="pn-status" role="status"></span></div>`;
}

const growTextarea = (ta) => { ta.style.height = "auto"; ta.style.height = ta.scrollHeight + 2 + "px"; };

// Opens (or focuses) the note box of a page.
function openPageNote(page) {
  const box = $(`.page-note[data-page="${page}"]`);
  if (!box) return;
  if (box.classList.contains("empty")) $("[data-add-note]", box).click();
  else $("textarea", box).focus();
}

// Autosaves page notes; returns a function that saves anything pending.
function wirePageNotes(slideID, unit, fileUrl) {
  const pages = $("#pages");
  const timers = new Map(); // page -> timeout
  let saving = Promise.resolve();
  const save = (box) => {
    const page = Number(box.dataset.page);
    clearTimeout(timers.get(page));
    timers.delete(page);
    const text = $("textarea", box).value;
    const status = $(".pn-status", box);
    status.textContent = "Saving…";
    saving = saving.then(() => api("PUT", `/api/slides/${encodeURIComponent(slideID)}/notes/${page}`, { text }))
      .then(() => { status.textContent = text.trim() ? "Saved" : "Removed"; })
      .catch((err) => { status.textContent = "Save failed: " + err.message; });
    return saving;
  };
  pages.addEventListener("click", (e) => {
    const add = e.target.closest("[data-add-note]");
    if (!add) return;
    const box = add.closest(".page-note");
    box.outerHTML = pageNoteBox(Number(box.dataset.page), "", unit);
    $(`.page-note[data-page="${box.dataset.page}"] textarea`, pages).focus();
  });
  pages.addEventListener("input", (e) => {
    const ta = e.target.closest(".page-note textarea");
    if (!ta) return;
    growTextarea(ta);
    const box = ta.closest(".page-note");
    $(".pn-status", box).textContent = "Unsaved";
    clearTimeout(timers.get(Number(box.dataset.page)));
    timers.set(Number(box.dataset.page), setTimeout(() => save(box), 700));
  });
  // Writing a note on a page shows that page in the preview.
  pages.addEventListener("focusin", (e) => {
    const box = e.target.closest(".page-note");
    if (!box) return;
    const frame = $("#pdf-frame");
    if (frame) frame.src = `${fileUrl}#page=${box.dataset.page}`;
    $$(".page.current").forEach((p) => p.classList.remove("current"));
    box.closest(".page").classList.add("current");
  });
  // An emptied note goes back to the "+ Add a note" button.
  pages.addEventListener("focusout", async (e) => {
    const ta = e.target.closest(".page-note textarea");
    if (!ta) return;
    const box = ta.closest(".page-note");
    if (timers.has(Number(box.dataset.page))) await save(box);
    if (!ta.value.trim() && document.activeElement !== ta) box.outerHTML = pageNoteBox(Number(box.dataset.page), null, unit);
  });
  $$(".page-note textarea", pages).forEach(growTextarea);
  return async () => {
    for (const page of [...timers.keys()]) save($(`.page-note[data-page="${page}"]`, pages));
    await saving;
  };
}

// The "Slide notes" tab: every page note in scope, grouped by deck; each one
// opens its deck at that page.
let slideNotesFilter = "";
async function listSlideNotes() {
  const q = scopeQuery();
  const [counts, courses, items] = await Promise.all([
    api("GET", "/api/counts" + q), api("GET", "/api/courses"),
    api("GET", "/api/slide-notes" + q),
  ]);
  $("#main").innerHTML = html`
    ${raw(libraryHead("slide-notes", counts, courses))}
    ${items.length ? raw(html`<div class="vocab-bar"><input type="search" id="sn-filter" placeholder="Filter slide notes" value="${slideNotesFilter}" autocomplete="off"></div>`) : ""}
    <div id="sn-list"></div>`;
  const render = () => {
    const f = slideNotesFilter.trim().toLowerCase();
    const shown = items.filter((it) => !f || it.text.toLowerCase().includes(f) || it.title.toLowerCase().includes(f));
    if (!items.length) {
      $("#sn-list").innerHTML = html`<div class="empty">No slide notes ${currentCourse || currentSubject || currentUnlisted ? "here " : ""}yet. Open a slide deck and click <b>+ Add a note</b> under any page to write next to it.</div>`;
      return;
    }
    if (!shown.length) return void ($("#sn-list").innerHTML = html`<div class="empty">No slide notes match.</div>`);
    // Group by deck, decks in order of their latest note.
    const decks = new Map();
    for (const it of shown) {
      if (!decks.has(it.slide_id)) decks.set(it.slide_id, []);
      decks.get(it.slide_id).push(it);
    }
    $("#sn-list").innerHTML = [...decks.values()].map((list) => {
      const d = list[0];
      const unit = d.kind === "pdf" ? "Page" : "Slide";
      list.sort((a, b) => a.page - b.page);
      return html`<section class="sn-deck">
        <div class="sn-head"><a class="sn-title" href="${link("slides/" + d.slide_id, { ...scope() })}">${d.title}</a>
          <span class="meta">${raw(classDateChip(d.class_date))}${raw(placeChip(d))}<span>${list.length} note${list.length > 1 ? "s" : ""}</span></span></div>
        ${list.map((it) => raw(html`<a class="sn-item" href="${link("slides/" + it.slide_id, { ...scope(), p: it.page, note: "1" })}">
          <span class="sn-page">${unit} ${it.page}</span><span class="sn-text">${it.text}</span><span class="sn-when">${fmtDate(it.updated)}</span></a>`))}
      </section>`;
    }).join("");
  };
  render();
  $("#sn-filter")?.addEventListener("input", (e) => { slideNotesFilter = e.target.value; render(); });
}

async function viewSlide(id, page, q) {
  const s = await api("GET", "/api/slides/" + encodeURIComponent(id));
  const terms = q ? (await api("GET", "/api/search?q=" + encodeURIComponent(q))).terms : [];
  const fileUrl = "/api/slides/" + encodeURIComponent(id) + "/file";
  const unit = s.kind === "pdf" ? "Page" : "Slide";
  const preview = s.kind === "pdf"
    ? html`<iframe id="pdf-frame" title="${s.title}" src="${fileUrl}#page=${page || 1}"></iframe>`
    : html`<div class="no-preview"><div><p>Browsers can't preview PowerPoint files.</p>
        <p><a class="button primary" href="${fileUrl}">Download ${s.filename}</a></p>
        <p class="hint">The text of every slide is shown alongside and is searchable.</p></div></div>`;
  const lower = terms.map((t) => t.toLowerCase());
  const notesByPage = Object.fromEntries((s.page_notes || []).map((n) => [n.page, n.text]));
  const pageHas = (txt, i) => lower.length && lower.some((t) => (txt + " " + (notesByPage[i + 1] || "")).toLowerCase().includes(t));

  $("#main").innerHTML = html`
    <div class="row toolbar">
      <a href="${link("all", { ...scope() })}">← Back to ${scopeLabel()}</a>
      ${q ? raw(html`<a href="${link("search", { q, ...scope() })}">← Back to results</a>`) : ""}
      <span class="spacer"></span>
      <span class="status" id="slide-status">${s.filename} · ${fmtSize(s.size)}</span>
      <a class="button" href="${fileUrl}?download=1">Download</a>
      <button type="button" class="danger" id="slide-delete">Delete</button>
    </div>
    <div id="vocab-banner" class="vocab-banner" hidden></div>
    <form class="slide-meta" id="slide-form">
      <label>Title <input name="title" value="${s.title}"></label>
      <div id="slide-place">${raw(placePicker(s.course, s.subject))}</div>
      <label title="The day of the class these slides are from">Class date <input type="date" name="class_date" value="${s.class_date}" required></label>
      <label>Tags <input name="tags" value="${(s.tags || []).join(", ")}"></label>
      <label class="full">Comment <input name="comment" value="${s.comment}" placeholder="Your own notes about this deck"></label>
    </form>
    <div class="viewer">
      ${raw(preview)}
      <div class="pages" id="pages">
        ${raw(s.pages.map((txt, i) => html`
          <div class="page ${pageHas(txt, i) ? "hit" : ""} ${page === i + 1 ? "current" : ""}" id="page-${i + 1}"><h4 data-page="${i + 1}">${unit} ${i + 1}</h4>${raw(txt ? highlight(txt, terms) : '<span class="muted">(no text on this ' + unit.toLowerCase() + ")</span>")}${raw(pageNoteBox(i + 1, notesByPage[i + 1], unit))}</div>`).join(""))}
      </div>
    </div>`;

  if (page) $("#page-" + page)?.scrollIntoView({ block: "start" });
  vocabBanner(parseHash().params.get("v"));
  const flushPageNotes = wirePageNotes(id, unit, fileUrl);
  leaveGuard = flushPageNotes;
  if (page && parseHash().params.get("note")) openPageNote(page);
  $$("#pages h4").forEach((h) => h.addEventListener("click", () => {
    const frame = $("#pdf-frame");
    if (frame) frame.src = `${fileUrl}#page=${h.dataset.page}`;
    $$(".page.current").forEach((p) => p.classList.remove("current"));
    h.parentElement.classList.add("current");
  }));

  const form = $("#slide-form");
  const placeBox = $("#slide-place");
  let place = { course: s.course, subject: s.subject || "", classSubject: "" };
  let timer;
  const saveSlideDetails = async () => {
    let fromNew = false;
    try {
      place = readPlace(placeBox);
      fromNew = $("select[name=place]", placeBox).value.startsWith("+");
    } catch { /* new class/subject not named yet */ }
    try {
      const saved = await api("PUT", "/api/slides/" + encodeURIComponent(id), {
        title: form.elements.title.value, course: place.course, subject: place.subject, tags: splitTags(form.tags.value), comment: form.comment.value,
        class_date: form.elements.class_date.value,
      });
      $("#slide-status").textContent = "Saved";
      if (fromNew) {
        await applyClassSubject(place);
        place.classSubject = "";
        await loadPlaces();
        placeBox.innerHTML = placePicker(saved.course, saved.subject);
        wirePlace();
      }
      loadCourses();
    } catch (err) {
      $("#slide-status").textContent = "Save failed: " + err.message;
    }
  };
  const wirePlace = () => wirePlacePicker(placeBox, () => { clearTimeout(timer); saveSlideDetails(); });
  wirePlace();
  form.addEventListener("input", (e) => {
    if (e.target.closest("#slide-place")) return; // saved by the picker itself
    clearTimeout(timer);
    $("#slide-status").textContent = "Unsaved changes";
    timer = setTimeout(saveSlideDetails, 800);
  });
  form.addEventListener("submit", (e) => e.preventDefault());
  $("#slide-delete").addEventListener("click", async () => {
    if (!confirm(`Delete "${s.title}"? The encrypted file will be removed. This cannot be undone.`)) return;
    await api("DELETE", "/api/slides/" + encodeURIComponent(id));
    toast("Slide deck deleted");
    location.hash = link("all", { ...scope() });
  });
}

// ---------------------------------------------------------------------------
// Search

$("#btn-advanced").addEventListener("click", () => {
  location.hash = link("search", { q: $("#search-input").value.trim(), ...scope() });
});

// Search-page settings that stick when the query changes: type and class-date range.
function searchExtras() {
  const { parts, params } = parseHash();
  if (parts[0] !== "search") return {};
  const o = {};
  for (const k of ["type", "from", "to"]) if (params.get(k)) o[k] = params.get(k);
  return o;
}

$("#search-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const q = $("#search-input").value.trim();
  const extras = searchExtras();
  if (q || extras.from || extras.to) location.hash = link("search", { q, ...scope(), ...extras });
});

function resultCard(r, q, t) {
  const href = r.type === "note"
    ? link("notes/" + r.id, { ...scope() })
    : link("slides/" + r.id, { ...scope(), q, p: r.pages?.[0]?.page });
  const unit = r.kind === "pdf" ? "Page" : "Slide";
  return html`
    <div class="card result">
      <a href="${href}" class="title">${raw(highlight(r.title, t))}</a>
      <div class="meta"><span class="badge">${r.type === "note" ? "note" : r.kind}</span>${raw(classDateChip(r.class_date))}${raw(placeChip(r))}${raw(tagChips(r.tags))}</div>
      ${r.type === "note" && r.snippet ? raw(html`<div class="excerpt">${raw(highlight(r.snippet, t))}</div>`) : ""}
      ${r.pages?.length ? raw(`<div class="hits">${r.pages.map((p) => html`
        <a class="hit" href="${link("slides/" + r.id, { ...scope(), q, p: p.page })}"><b>${unit} ${p.page}</b>${p.in_note ? raw('<span class="badge">your note</span> ') : ""}${raw(highlight(p.snippet, t))}</a>`).join("")}</div>`) : ""}
    </div>`;
}

// Filters under the search heading: subject, class and type, plus syntax tips.
function refinePanel(courses, type, range) {
  const subjects = [...new Set(courses.map((c) => c.subject).filter(Boolean))].sort((a, b) => a.localeCompare(b));
  const classes = courses.filter((c) => !currentSubject || (c.subject || "").toLowerCase() === currentSubject.toLowerCase());
  const opt = (value, label, selected) => html`<option value="${value}" ${selected ? "selected" : ""}>${label}</option>`;
  const eq = (a, b) => a.toLowerCase() === b.toLowerCase();
  return html`
    <form id="refine" class="refine">
      <div class="refine-row">
        <label>Subject
          <select name="subject">${raw(opt("", "Any subject", !currentSubject) + subjects.map((x) => opt(x, x, eq(x, currentSubject))).join(""))}</select>
        </label>
        <label>Class
          <select name="course">${raw(opt("", currentSubject ? "Any class in " + currentSubject : "Any class", !currentCourse) + classes.map((c) => opt(c.name, c.name, eq(c.name, currentCourse))).join(""))}</select>
        </label>
        <label>Show
          <select name="type">${raw(opt("", "Notes and slides", !type) + opt("notes", "Notes only", type === "notes") + opt("slides", "Slides only", type === "slides"))}</select>
        </label>
        <label title="Class date, from this day">From <input type="date" name="from" value="${range.from}" max="${range.to}"></label>
        <label title="Class date, up to this day">To <input type="date" name="to" value="${range.to}" min="${range.from}"></label>
        <button type="button" class="ghost" id="refine-clear">Clear filters</button>
      </div>
      <ul class="hint search-tips">
        <li><code>tree mito</code>: everything that has all of these words, anywhere. Results with the words side by side come first.</li>
        <li><code>krebs cycle, ATP</code>: commas split your search into separate phrases. This needs "krebs cycle" together, plus "ATP".</li>
        <li><code>"is the"</code>: only that exact phrase. <code>-exam</code>: leave out anything with "exam".</li>
        <li>Dates: <code>oct 3</code>, <code>10/3</code>, <code>monday</code>, <code>yesterday</code>, <code>last week</code>, <code>mitosis since nov 1</code>.</li>
      </ul>
    </form>`;
}

function wireRefine(q, courses) {
  const form = $("#refine");
  const go = (params) => { location.hash = link("search", { q, ...params }); };
  form.addEventListener("change", (e) => {
    const f = form.elements;
    let course = f.course.value;
    const subject = f.subject.value;
    // Changing subject drops a class that isn't in it.
    if (e.target === f.subject && course) {
      const c = courses.find((x) => x.name === course);
      if (subject && (c?.subject || "").toLowerCase() !== subject.toLowerCase()) course = "";
    }
    go({ subject, course, type: f.type.value, from: f.from.value, to: f.to.value, dates: parseHash().params.get("dates") });
  });
  $("#refine-clear").addEventListener("click", () => go({}));
}

async function runSearch(q) {
  $("#search-input").value = q;
  const params = parseHash().params;
  const type = params.get("type") || "";
  const range = { from: params.get("from") || "", to: params.get("to") || "" };
  const datesOff = params.get("dates") === "0";
  const active = !!(q || range.from || range.to);
  const query = { q, ...scope(), ...range, dmy: DAY_FIRST ? "1" : "", dates: datesOff ? "0" : "" };
  const [res, courses] = await Promise.all([
    active ? api("GET", "/api/search?" + new URLSearchParams(Object.entries(query).filter(([, v]) => v))) : { terms: [], results: [] },
    api("GET", "/api/courses"),
  ]);
  // Links on this page keep the type, date range and date reading.
  const here = (o) => link("search", { q, subject: currentSubject, course: currentCourse, type, ...range, dates: datesOff ? "0" : "", ...o });
  if (type === "notes") res.results = res.results.filter((r) => r.type === "note");
  if (type === "slides") res.results = res.results.filter((r) => r.type === "slide");
  const t = res.terms;
  const nNotes = res.results.filter((r) => r.type === "note").length;
  const nSlides = res.results.length - nNotes;

  // Unless one course is selected, split results by course. Groups are ordered
  // by their best match (results arrive best-first); "No course" goes last.
  let body;
  if (!active) {
    body = html`<div class="empty">Type what you're looking for in the search bar above, or a class date such as <b>oct 3</b> or <b>monday</b>, then narrow it down with these filters.</div>`;
  } else if (!res.results.length) {
    body = html`<div class="empty">Nothing matched. Try fewer or shorter words; partial words match too (“photo” finds “photosynthesis”).</div>`;
  } else {
    const exact = res.phrase ? res.results.filter((r) => r.exact) : [];
    const rest = res.phrase ? res.results.filter((r) => !r.exact) : res.results;
    const section = (title, list) => html`<h3 class="match-kind">${raw(title)} <span class="count">${list.length}</span></h3>`;
    body = res.phrase
      ? (exact.length
          ? section(html`Exact phrase “${res.phrase}”`, exact) + groupResults(exact)
          : html`<p class="hint match-none">No exact matches for “${res.phrase}”.</p>`) +
        (rest.length ? section("Contains all the words", rest) + groupResults(rest) : "")
      : groupResults(res.results);
  }

  // Unless one course is selected, split a list of results by course.
  function groupResults(list) {
    if (currentCourse) return `<div class="cards">${list.map((r) => resultCard(r, q, t)).join("")}</div>`;
    const groups = new Map();
    for (const r of list) {
      const key = (r.course || "").toLowerCase();
      if (!groups.has(key)) groups.set(key, { name: r.course, items: [] });
      groups.get(key).items.push(r);
    }
    const none = groups.get("");
    groups.delete("");
    const ordered = [...groups.values()];
    if (none) ordered.push(none);
    const subjectOf = (name) => courses.find((c) => c.name.toLowerCase() === (name || "").toLowerCase())?.subject;
    return ordered.map((g) => html`
      <section class="result-group">
        <h3>${g.name
          ? raw(html`<a href="${here({ course: g.name })}">${g.name}</a>${subjectOf(g.name) && !currentSubject ? raw(html` <span class="muted">· ${subjectOf(g.name)}</span>`) : ""}`)
          : "No course"} <span class="count">${g.items.length}</span></h3>
        <div class="cards">${raw(g.items.map((r) => resultCard(r, q, t)).join(""))}</div>
      </section>`).join("");
  }

  // Say how a typed date was read, with a way out ("1/2 cup" isn't a date).
  let dateNote = "";
  if (res.date) {
    dateNote = html`<p class="date-note">📅 Class date: <b>${res.date.label}</b>.
      <a href="${here({ dates: "0" })}">Search for “${res.date.text}” as words instead</a></p>`;
  } else if (datesOff) {
    dateNote = html`<p class="date-note">Searching dates as plain words. <a href="${here({ dates: "" })}">Read dates as class dates</a></p>`;
  }
  const rangeLabel = range.from || range.to
    ? " · class dates " + (range.from ? fmtClassDate(range.from) : "…") + " – " + (range.to ? fmtClassDate(range.to) : "…")
    : "";

  $("#main").innerHTML = html`
    <div class="list-head">
      <h2>${q ? raw(html`Results for “${q}”`) : "Search"}${currentCourse || currentSubject ? " in " + (currentCourse || currentSubject) : ""}</h2>
      ${active ? raw(html`<span class="muted">${nNotes} note${nNotes === 1 ? "" : "s"}, ${nSlides} slide deck${nSlides === 1 ? "" : "s"}${rangeLabel}</span>`) : ""}
    </div>
    ${raw(dateNote)}
    <div id="vocab-banner" class="vocab-banner" hidden></div>
    ${raw(refinePanel(courses, type, range))}
    ${raw(body)}`;
  wireRefine(q, courses);

  // Searching a word or short phrase: show its Vocab entry (definition first).
  const plain = q.replace(/^"(.*)"$/, "$1").trim();
  if (plain && !res.date && !res.common_words && !/[",]|(^|\s)-/.test(plain) && plain.split(/\s+/).length <= 4) {
    const where = currentCourse ? [currentCourse]
      : [...new Set(res.results.map((r) => r.course).filter(Boolean))];
    vocabBanner(plain, where);
  }
}

// ---------------------------------------------------------------------------
// Boot

(async () => {
  try {
    const me = await api("GET", "/api/me");
    await showApp(me.username, me.has_recovery_key);
  } catch {
    showAuth();
  }
})();
