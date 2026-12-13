/* QuestionGo! questionnaire editor - vanilla JS, no dependencies */
"use strict";

var T = {};
try {
  var te = document.getElementById("editor-translations");
  if (te) { T = JSON.parse(te.textContent); }
} catch (e) { T = {}; }

function t(key) { return T[key] || key; }

function typeDisplay(typeName) {
  var schema = typeSchemas[typeName];
  return (schema && schema.displayName) ? schema.displayName : typeName;
}

var SERVER_PATH = "";
var typeSchemas = {};
var formats = [];
var pwMethods = [];
var languages = [];
var currentDraft = null;
var saveTimer = null;

var WEEKDAYS = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"];
var DATE_RE = /^\d{4}-\d{2}-\d{2}$/;
var TIME_RE = /^([01]\d|2[0-3]):[0-5]\d$/;
var ID_RE = /^[A-Za-z0-9-]+$/;
var SLUG_RE = /^[a-z0-9][a-z0-9-]{0,63}$/;

function api(path, opts) {
  opts = opts || {};
  opts.headers = opts.headers || {};
  return fetch(SERVER_PATH + path, opts).then(function (r) {
    var ct = r.headers.get("Content-Type") || "";
    if (ct.indexOf("application/json") >= 0) {
      return r.json().then(function (j) { j._status = r.status; return j; });
    }
    return r.blob().then(function (b) { return { _status: r.status, _blob: b }; });
  });
}

function authFields() {
  return { user: document.getElementById("editor-user").value.trim(), pw: document.getElementById("editor-pw").value };
}

function formPost(path, fields) {
  var body = new URLSearchParams();
  for (var k in fields) { body.append(k, fields[k]); }
  return api(path, { method: "POST", body: body });
}

function authPost(path, fields) {
  var f = authFields();
  for (var k in fields) { f[k] = fields[k]; }
  return formPost(path, f);
}

function setStatus(id, msg, cls) {
  var e = document.getElementById(id);
  e.textContent = msg || "";
  e.className = cls || "";
}

function showValidationErrors(errors) {
  var div = document.getElementById("validation-errors");
  div.textContent = errors.length ? errors.map(function (e) { return "• " + e; }).join("\n") : "";
}

/* ---------- localStorage drafts ---------- */

function draftIndex() {
  try { return JSON.parse(localStorage.getItem("questiongo.editor.index") || "[]"); } catch (e) { return []; }
}

function saveDraftIndex(idx) {
  localStorage.setItem("questiongo.editor.index", JSON.stringify(idx));
}

function saveDraft() {
  if (!currentDraft) { return; }
  localStorage.setItem("questiongo.editor.draft." + currentDraft.slug, JSON.stringify(currentDraft));
  var idx = draftIndex();
  if (idx.indexOf(currentDraft.slug) < 0) { idx.push(currentDraft.slug); saveDraftIndex(idx); }
  renderDraftList();
}

function scheduleSave() {
  if (saveTimer) { clearTimeout(saveTimer); }
  saveTimer = setTimeout(saveDraft, 500);
}

function loadDraft(slug) {
  var raw = localStorage.getItem("questiongo.editor.draft." + slug);
  if (!raw) { return null; }
  try { return JSON.parse(raw); } catch (e) { return null; }
}

function deleteDraft(slug) {
  localStorage.removeItem("questiongo.editor.draft." + slug);
  var idx = draftIndex().filter(function (s) { return s !== slug; });
  saveDraftIndex(idx);
  renderDraftList();
}

function renderDraftList() {
  var div = document.getElementById("draft-list");
  div.innerHTML = "";
  var idx = draftIndex();
  if (idx.length === 0) {
    div.textContent = t("EditorNoDrafts");
    return;
  }
  var ul = document.createElement("ul");
  idx.forEach(function (slug) {
    var li = document.createElement("li");
    var b = document.createElement("input");
    b.type = "button";
    b.value = t("EditorOpenDraft") + " " + slug;
    b.onclick = function () { openDraft(slug); };
    var d = document.createElement("input");
    d.type = "button";
    d.value = t("EditorDelete");
    d.onclick = function () { deleteDraft(slug); };
    li.appendChild(b);
    li.appendChild(document.createTextNode(" "));
    li.appendChild(d);
    ul.appendChild(li);
  });
  div.appendChild(ul);
}

/* ---------- draft model <-> bundle ---------- */

function newDraft(slug) {
  return {
    slug: slug,
    meta: {
      Language: languages[0] || "", Contact: "", Open: true,
      Password: "", PasswordMethod: pwMethods[0] || "plain",
      StartFormat: defaultFormat(), EndFormat: defaultFormat(),
      startText: "", endText: "",
      ShowProgress: true, AllowBack: true,
      RandomOrderPages: false, DoNotRandomiseFirstNPages: 0, DoNotRandomiseLastNPages: 0
    },
    pages: []
  };
}

function defaultFormat() {
  return formats.indexOf("markdown") >= 0 ? "markdown" : (formats[0] || "markdown");
}

function applyQuestionDefaults(q) {
  var schema = typeSchemas[q.type];
  if (!schema) { return; }
  schema.fields.forEach(function (f) {
    if (q.data[f.name] === undefined || q.data[f.name] === null || q.data[f.name] === "") {
      if (f.type === "format") {
        q.data[f.name] = defaultFormat();
      } else if (f.default !== undefined && f.default !== null && f.default !== "") {
        q.data[f.name] = f.default;
      }
    }
  });
}

function nextQuestionID() {
  var used = {};
  if (currentDraft) {
    currentDraft.pages.forEach(function (p) {
      p.questions.forEach(function (q) { used[q.id] = true; });
    });
  }
  var n = 1;
  while (used["q" + n]) { n++; }
  return "q" + n;
}

function draftToBundle(d) {
  d.pages.forEach(function (p) {
    p.questions.forEach(function (question) { applyQuestionDefaults(question); });
  });
  var q = {
    Password: d.meta.Password,
    PasswordMethod: d.meta.PasswordMethod,
    Open: d.meta.Open,
    Language: d.meta.Language,
    Start: "start.txt",
    StartFormat: d.meta.StartFormat,
    End: "end.txt",
    EndFormat: d.meta.EndFormat,
    Contact: d.meta.Contact,
    RandomOrderPages: d.meta.RandomOrderPages,
    DoNotRandomiseFirstNPages: d.meta.DoNotRandomiseFirstNPages,
    DoNotRandomiseLastNPages: d.meta.DoNotRandomiseLastNPages,
    ShowProgress: d.meta.ShowProgress,
    AllowBack: d.meta.AllowBack,
    Pages: []
  };
  d.pages.forEach(function (p) {
    var qs = [];
    p.questions.forEach(function (question) {
      qs.push([question.id, question.type, question.id + ".json"]);
    });
    q.Pages.push({ RandomOrderQuestions: p.random, Questions: qs });
  });
  var files = {
    "questionnaire.json": JSON.stringify(q, null, 4),
    "start.txt": d.meta.startText,
    "end.txt": d.meta.endText
  };
  d.pages.forEach(function (p) {
    p.questions.forEach(function (question) {
      files[question.id + ".json"] = JSON.stringify(question.data, null, 4);
    });
  });
  return { files: files };
}

function bundleToDraft(slug, bundle) {
  var q = JSON.parse(bundle.files["questionnaire.json"]);
  var d = newDraft(slug);
  d.meta.Language = q.Language || "";
  d.meta.Contact = q.Contact || "";
  d.meta.Open = !!q.Open;
  d.meta.Password = q.Password || "";
  d.meta.PasswordMethod = q.PasswordMethod || "";
  d.meta.StartFormat = q.StartFormat || d.meta.StartFormat;
  d.meta.EndFormat = q.EndFormat || d.meta.EndFormat;
  d.meta.startText = bundle.files[q.Start] || "";
  d.meta.endText = bundle.files[q.End] || "";
  d.meta.ShowProgress = !!q.ShowProgress;
  d.meta.AllowBack = !!q.AllowBack;
  d.meta.RandomOrderPages = !!q.RandomOrderPages;
  d.meta.DoNotRandomiseFirstNPages = q.DoNotRandomiseFirstNPages || 0;
  d.meta.DoNotRandomiseLastNPages = q.DoNotRandomiseLastNPages || 0;
  d.pages = [];
  (q.Pages || []).forEach(function (p) {
    var page = { random: !!p.RandomOrderQuestions, questions: [] };
    (p.Questions || []).forEach(function (entry) {
      var data = {};
      try { data = JSON.parse(bundle.files[entry[2]] || "{}"); } catch (e) { /* keep empty */ }
      page.questions.push({ id: entry[0], type: entry[1], data: data });
    });
    d.pages.push(page);
  });
  return d;
}

/* ---------- client-side validation ---------- */

function markInvalid(elm, invalid) {
  if (!elm) { return; }
  elm.classList.toggle("invalid", !!invalid);
}

function validateDraft(d) {
  var errors = [];
  var m = d.meta;

  if (!SLUG_RE.test(d.slug)) {
    errors.push(t("ValSlugMatch") + " " + SLUG_RE + " (got '" + d.slug + "')");
    markInvalid(document.getElementById("editor-slug"), true);
  } else {
    markInvalid(document.getElementById("editor-slug"), false);
  }
  if (!m.Password) {
    errors.push(t("ValPasswordEmpty"));
    markInvalid(document.getElementById("meta-password"), true);
  } else {
    markInvalid(document.getElementById("meta-password"), false);
  }
  if (!m.Contact.trim()) {
    errors.push(t("ValContactEmpty"));
    markInvalid(document.getElementById("meta-contact"), true);
  } else {
    markInvalid(document.getElementById("meta-contact"), false);
  }
  if (!m.startText.trim()) {
    errors.push(t("ValStartEmpty"));
    markInvalid(document.getElementById("meta-start"), true);
  } else {
    markInvalid(document.getElementById("meta-start"), false);
  }
  if (!m.endText.trim()) {
    errors.push(t("ValEndEmpty"));
    markInvalid(document.getElementById("meta-end"), true);
  } else {
    markInvalid(document.getElementById("meta-end"), false);
  }
  if (!m.PasswordMethod) {
    errors.push(t("ValPwMethodEmpty"));
    markInvalid(document.getElementById("meta-pwmethod"), true);
  }

  if (!d.pages.length) {
    errors.push(t("ValNoPages"));
  }

  var seenIDs = {};
  d.pages.forEach(function (p, pi) {
    if (!p.questions.length) {
      errors.push(t("ValPageQuestion") + " " + (pi + 1) + " " + t("ValPageNoQuestions"));
    }
    p.questions.forEach(function (q, qi) {
      var where = t("ValPageQuestion") + " " + (pi + 1) + ", " + t("ValQuestion") + " " + (qi + 1) + " (" + (q.id || t("ValNoID")) + ")";
      if (!q.id || !ID_RE.test(q.id)) {
        errors.push(where + ": " + t("ValIDMatch") + " " + ID_RE);
      } else if (q.id.indexOf("_") >= 0) {
        errors.push(where + ": " + t("ValIDUnderscore"));
      } else if (seenIDs[q.id]) {
        errors.push(where + ": " + t("ValIDDuplicate") + " '" + q.id + "'");
      } else {
        seenIDs[q.id] = true;
      }

      var schema = typeSchemas[q.type];
      if (!schema) {
        errors.push(where + ": " + t("ValUnknownType") + " '" + q.type + "'");
        return;
      }
      schema.fields.forEach(function (f) {
        var v = q.data[f.name];
        var bad = false;
        if (f.required) {
          if (v === undefined || v === null || v === "") { bad = true; }
          else if ((f.type === "pairlist" || f.type === "triplelist") && (!v.length || v.some(function (p) { return !p[0]; }))) { bad = true; }
          else if ((f.type === "stringlist" || f.type === "weekdaylist" || f.type === "timelist" || f.type === "datelist") && !v.length) { bad = true; }
          else if ((f.type === "text" || f.type === "textarea") && !String(v).trim()) { bad = true; }
        }
        if (f.type === "number" && v !== undefined && v !== null && v !== "" && !Number.isInteger(Number(v))) {
          bad = true;
          errors.push(where + ": field '" + f.label + "' " + t("ValMustBeInteger"));
        }
        if ((f.type === "pairlist" || f.type === "triplelist") && v) {
          var ids = {};
          v.forEach(function (pair) {
            if (!pair[0]) { return; }
            if (ids[pair[0]]) { errors.push(where + ": " + t("ValDuplicateAnswerID") + " '" + pair[0] + "' in '" + f.label + "'"); }
            ids[pair[0]] = true;
          });
        }
        if (f.type === "date" && v && !DATE_RE.test(v)) {
          bad = true;
          errors.push(where + ": field '" + f.label + "' " + t("ValMustBeDate"));
        }
        if (f.type === "timelist" && v) {
          v.forEach(function (t) {
            if (t !== "notime" && !TIME_RE.test(t)) {
              errors.push(where + ": " + t("ValInvalidTime") + " '" + t + "' in '" + f.label + "' (" + t("PhTimeList") + ")");
            }
          });
        }
        if (f.type === "datelist" && v) {
          v.forEach(function (t) {
            if (!DATE_RE.test(t)) {
              errors.push(where + ": " + t("ValInvalidDate") + " '" + t + "' in '" + f.label + "' (" + t("PhDateList") + ")");
            }
          });
        }
        if (f.required && bad && errors.indexOf(where + ": required field '" + f.label + "' is empty/invalid") < 0) {
          errors.push(where + ": " + t("ValRequiredField") + " '" + f.label + "'");
        }
        if (q._inputs && q._inputs[f.name]) {
          markInvalid(q._inputs[f.name], bad);
        }
      });

      if (q.type === "range") {
        var mn = Number(q.data.Min), mx = Number(q.data.Max), st = Number(q.data.Step);
        if (!(mn <= mx)) { errors.push(where + ": " + t("ValMinMax")); }
        if (!(st >= 1)) { errors.push(where + ": " + t("ValStepMin")); }
      }
      if (q.type === "appointment") {
        var fd = q.data.FirstDate, ld = q.data.LastDate;
        if (DATE_RE.test(fd) && DATE_RE.test(ld) && ld < fd) {
          errors.push(where + ": " + t("ValLastBeforeFirst"));
        }
        if (q.data.Days && !q.data.Days.length) {
          errors.push(where + ": " + t("ValWeekdayRequired"));
        }
        if (q.data.Time && !q.data.Time.length) {
          errors.push(where + ": " + t("ValTimeRequired"));
        }
      }
    });
  });

  return errors;
}

/* ---------- rendering ---------- */

function el(tag, attrs, children) {
  var e = document.createElement(tag);
  if (attrs) {
    for (var k in attrs) {
      if (k === "text") { e.textContent = attrs[k]; }
      else { e.setAttribute(k, attrs[k]); }
    }
  }
  (children || []).forEach(function (c) { e.appendChild(c); });
  return e;
}

function requiredLabel(text, required) {
  var l = el("label", { text: text + ": " });
  if (required) { l.className = "req"; }
  return l;
}

function fieldInput(field, value, onChange) {
  var input;
  switch (field.type) {
    case "bool":
      input = el("input", { type: "checkbox" });
      input.checked = !!value;
      input.onchange = function () { onChange(input.checked); };
      return input;
    case "number":
      input = el("input", { type: "number", step: "1" });
      input.value = value !== undefined && value !== null ? value : 0;
      input.oninput = function () { onChange(parseInt(input.value, 10) || 0); };
      return input;
    case "date":
      input = el("input", { type: "date" });
      input.value = value || "";
      input.onchange = function () { onChange(input.value); };
      return input;
    case "textarea":
      input = el("textarea", { rows: "3" });
      if (field.hint) { input.placeholder = field.hint; }
      input.value = value || "";
      input.oninput = function () { onChange(input.value); };
      return input;
    case "format":
      input = el("select");
      formats.forEach(function (f) {
        var o = el("option", { value: f, text: f });
        if (f === value) { o.selected = true; }
        input.appendChild(o);
      });
      input.onchange = function () { onChange(input.value); };
      return input;
    case "weekdaylist": {
      input = el("span");
      WEEKDAYS.forEach(function (wd) {
        var cb = el("input", { type: "checkbox", id: "wd-" + wd });
        cb.checked = (value || []).indexOf(wd) >= 0;
        cb.onchange = function () {
          var cur = (value || []).slice();
          var i = cur.indexOf(wd);
          if (cb.checked && i < 0) { cur.push(wd); }
          if (!cb.checked && i >= 0) { cur.splice(i, 1); }
          onChange(cur);
        };
        input.appendChild(cb);
        input.appendChild(el("label", { text: wd, "for": "wd-" + wd }));
        input.appendChild(document.createTextNode(" "));
      });
      return input;
    }
    case "stringlist":
    case "timelist":
    case "datelist":
      input = el("textarea", { rows: "3" });
      input.placeholder = field.hint || (field.type === "timelist" ? t("PhTimeList") :
                          field.type === "datelist" ? t("PhDateList") : t("PhStringList"));
      input.value = (value || []).join("\n");
      input.oninput = function () {
        onChange(input.value.split("\n").map(function (s) { return s.trim(); }).filter(function (s) { return s.length > 0; }));
      };
      return input;
    case "pairlist":
      input = el("textarea", { rows: "4" });
      input.placeholder = field.hint || t("PhPairList");
      input.value = (value || []).map(function (p) { return p[0] + " | " + (p[1] || ""); }).join("\n");
      input.oninput = function () {
        onChange(input.value.split("\n").filter(function (s) { return s.trim().length > 0; }).map(function (line) {
          var parts = line.split("|");
          return [ (parts[0] || "").trim(), (parts.slice(1).join("|")).trim() ];
        }));
      };
      return input;
    case "triplelist":
      input = el("textarea", { rows: "4" });
      input.placeholder = field.hint || t("PhTripleList");
      input.value = (value || []).map(function (p) { return [p[0], p[1] || "", p[2] || ""].join(" | "); }).join("\n");
      input.oninput = function () {
        onChange(input.value.split("\n").filter(function (s) { return s.trim().length > 0; }).map(function (line) {
          var parts = line.split("|").map(function (s) { return s.trim(); });
          while (parts.length < 3) { parts.push(""); }
          return [parts[0], parts[1], parts.slice(2).join(" | ")];
        }));
      };
      return input;
    default:
      input = el("input", { type: "text" });
      if (field.hint) { input.placeholder = field.hint; }
      input.value = value || "";
      input.oninput = function () { onChange(input.value); };
      return input;
  }
}

function applyQuestionDefaultsAndRender(page, q, container) {
  renderQuestion(page, q, container);
}

function renderQuestion(page, q, container, pageIndex) {
  applyQuestionDefaults(q);
  q._inputs = {};
  container.innerHTML = "";
  container.className = "question-box";
  var head = el("div", { "class": "question-head" });
  head.appendChild(el("span", { "class": "qtype-badge", text: typeDisplay(q.type) }));
  head.appendChild(document.createTextNode(" "));
  head.appendChild(el("label", { text: t("EditorID") + ": ", "class": "req" }));
  var idInput = el("input", { type: "text", value: q.id, pattern: "[A-Za-z0-9-]+", style: "width:10em" });
  idInput.oninput = function () { q.id = idInput.value.trim(); scheduleSave(); };
  head.appendChild(idInput);
  head.appendChild(document.createTextNode(" "));
  head.appendChild(el("label", { text: t("EditorChangeType") + ": " }));
  var typeSelect = el("select");
  Object.keys(typeSchemas).forEach(function (t) {
    var o = el("option", { value: t, text: typeDisplay(t) });
    if (t === q.type) { o.selected = true; }
    typeSelect.appendChild(o);
  });
  typeSelect.onchange = function () {
    q.type = typeSelect.value;
    q.data = {};
    applyQuestionDefaults(q);
    scheduleSave();
    renderQuestion(page, q, container, pageIndex);
  };
  head.appendChild(typeSelect);
  head.appendChild(document.createTextNode(" "));
  var up = el("input", { type: "button", value: "↑", title: t("EditorMoveUp") });
  up.onclick = function () {
    var i = page.questions.indexOf(q);
    if (i > 0) {
      page.questions.splice(i, 1);
      page.questions.splice(i - 1, 0, q);
      scheduleSave();
      renderPages();
    }
  };
  var down = el("input", { type: "button", value: "↓", title: t("EditorMoveDown") });
  down.onclick = function () {
    var i = page.questions.indexOf(q);
    if (i >= 0 && i < page.questions.length - 1) {
      page.questions.splice(i, 1);
      page.questions.splice(i + 1, 0, q);
      scheduleSave();
      renderPages();
    }
  };
  head.appendChild(up);
  head.appendChild(down);
  head.appendChild(document.createTextNode(" "));
  var moveSel = el("select", { title: t("EditorPage") });
  currentDraft.pages.forEach(function (pp, i) {
    var o = el("option", { value: i, text: t("EditorPage") + " " + (i + 1) });
    if (i === pageIndex) { o.selected = true; }
    moveSel.appendChild(o);
  });
  var moveBtn = el("input", { type: "button", value: t("EditorMoveToPage") });
  moveBtn.onclick = function () {
    var target = parseInt(moveSel.value, 10);
    var from = page.questions.indexOf(q);
    if (from >= 0 && target >= 0 && target < currentDraft.pages.length && target !== pageIndex) {
      page.questions.splice(from, 1);
      currentDraft.pages[target].questions.push(q);
      scheduleSave();
      renderPages();
    }
  };
  head.appendChild(moveSel);
  head.appendChild(moveBtn);
  head.appendChild(document.createTextNode(" "));
  var rm = el("input", { type: "button", value: t("EditorRemoveQuestion") });
  rm.onclick = function () {
    page.questions = page.questions.filter(function (x) { return x !== q; });
    scheduleSave();
    renderPages();
  };
  head.appendChild(rm);
  container.appendChild(head);

  var schema = typeSchemas[q.type];
  if (!schema) { return; }
  schema.fields.forEach(function (f) {
    var row = el("p");
    row.appendChild(requiredLabel(f.label, f.required));
    var inp = fieldInput(f, q.data[f.name], function (v) {
      q.data[f.name] = v;
      scheduleSave();
    });
    q._inputs[f.name] = inp;
    row.appendChild(inp);
    container.appendChild(row);
  });
}

function renderPages() {
  var div = document.getElementById("pages");
  div.innerHTML = "";
  if (!currentDraft) { return; }
  currentDraft.pages.forEach(function (p, pi) {
    var box = el("div", { "class": "page-box" });
    box.appendChild(el("h2", { text: t("EditorPage") + " " + (pi + 1) }));
    var head = el("p");
    var rand = el("input", { type: "checkbox" });
    rand.checked = p.random;
    rand.onchange = function () { p.random = rand.checked; scheduleSave(); };
    head.appendChild(rand);
    head.appendChild(el("label", { text: " " + t("EditorRandomOrder") }));
    head.appendChild(document.createTextNode(" "));
    var upPage = el("input", { type: "button", value: "↑", title: t("EditorMoveUp") });
    upPage.onclick = function () {
      var i = currentDraft.pages.indexOf(p);
      if (i > 0) {
        currentDraft.pages.splice(i, 1);
        currentDraft.pages.splice(i - 1, 0, p);
        scheduleSave();
        renderPages();
      }
    };
    var downPage = el("input", { type: "button", value: "↓", title: t("EditorMoveDown") });
    downPage.onclick = function () {
      var i = currentDraft.pages.indexOf(p);
      if (i >= 0 && i < currentDraft.pages.length - 1) {
        currentDraft.pages.splice(i, 1);
        currentDraft.pages.splice(i + 1, 0, p);
        scheduleSave();
        renderPages();
      }
    };
    head.appendChild(upPage);
    head.appendChild(downPage);
    head.appendChild(document.createTextNode(" "));
    var rmPage = el("input", { type: "button", value: t("EditorRemovePage") });
    rmPage.onclick = function () {
      currentDraft.pages = currentDraft.pages.filter(function (x) { return x !== p; });
      scheduleSave();
      renderPages();
    };
    head.appendChild(rmPage);
    box.appendChild(head);

    p.questions.forEach(function (q) {
      var qbox = el("div");
      renderQuestion(p, q, qbox, pi);
      box.appendChild(qbox);
    });

    var addQ = el("p", { "class": "add-question" });
    var sel = el("select");
    Object.keys(typeSchemas).forEach(function (t) { sel.appendChild(el("option", { value: t, text: typeDisplay(t) })); });
    var btn = el("input", { type: "button", value: t("EditorAddQuestion") });
    btn.onclick = function () {
      var q = { id: nextQuestionID(), type: sel.value, data: {} };
      applyQuestionDefaults(q);
      p.questions.push(q);
      scheduleSave();
      renderPages();
    };
    addQ.appendChild(sel);
    addQ.appendChild(document.createTextNode(" "));
    addQ.appendChild(btn);
    box.appendChild(addQ);
    div.appendChild(box);
  });
}

function renderMeta() {
  if (!currentDraft) { return; }
  var m = currentDraft.meta;
  document.getElementById("meta-language").value = m.Language;
  document.getElementById("meta-contact").value = m.Contact;
  document.getElementById("meta-open").checked = m.Open;
  document.getElementById("meta-password").value = m.Password;
  document.getElementById("meta-pwmethod").value = m.PasswordMethod;
  document.getElementById("meta-start").value = m.startText;
  document.getElementById("meta-startformat").value = m.StartFormat;
  document.getElementById("meta-end").value = m.endText;
  document.getElementById("meta-endformat").value = m.EndFormat;
  document.getElementById("meta-showprogress").checked = m.ShowProgress;
  document.getElementById("meta-allowback").checked = m.AllowBack;
  document.getElementById("meta-randompages").checked = m.RandomOrderPages;
  document.getElementById("meta-randfirst").value = m.DoNotRandomiseFirstNPages;
  document.getElementById("meta-randlast").value = m.DoNotRandomiseLastNPages;
  document.getElementById("editor-slug").value = currentDraft.slug;
}

function readMeta() {
  if (!currentDraft) { return; }
  var m = currentDraft.meta;
  m.Language = document.getElementById("meta-language").value;
  m.Contact = document.getElementById("meta-contact").value;
  m.Open = document.getElementById("meta-open").checked;
  m.Password = document.getElementById("meta-password").value;
  m.PasswordMethod = document.getElementById("meta-pwmethod").value;
  m.startText = document.getElementById("meta-start").value;
  m.StartFormat = document.getElementById("meta-startformat").value;
  m.endText = document.getElementById("meta-end").value;
  m.EndFormat = document.getElementById("meta-endformat").value;
  m.ShowProgress = document.getElementById("meta-showprogress").checked;
  m.AllowBack = document.getElementById("meta-allowback").checked;
  m.RandomOrderPages = document.getElementById("meta-randompages").checked;
  m.DoNotRandomiseFirstNPages = parseInt(document.getElementById("meta-randfirst").value, 10) || 0;
  m.DoNotRandomiseLastNPages = parseInt(document.getElementById("meta-randlast").value, 10) || 0;
  currentDraft.slug = document.getElementById("editor-slug").value.trim();
}

function showEditor(show) {
  ["box-meta", "box-pages", "box-actions"].forEach(function (id) {
    document.getElementById(id).style.display = show ? "" : "none";
  });
}

function openDraft(slug) {
  var d = loadDraft(slug);
  if (!d) { setStatus("access-status", t("EditorNoDraftWithSlug") + " " + slug, "error"); return; }
  currentDraft = d;
  renderMeta();
  renderPages();
  showEditor(true);
  setStatus("access-status", slug + " " + t("EditorDraftLoaded"), "ok");
}

/* ---------- committed surveys ---------- */

function refreshCommitted() {
  authPost("/editor/committed", {}).then(function (j) {
    if (!j.ok) { setStatus("access-status", t("EditorErrorPrefix") + ": " + (j.error || t("EditorForbidden")), "error"); renderCommitted([], {}); return; }
    setStatus("access-status", "", "");
    renderCommitted(j.keys, j.open || {});
  });
}

function renderCommitted(keys, openMap) {
  var div = document.getElementById("committed-list");
  div.innerHTML = "";
  if (!keys || keys.length === 0) {
    div.textContent = t("EditorNoCommitted");
    return;
  }
  var table = el("table", { style: "width:100%" });
  var thead = el("thead");
  var hr = el("tr");
  [t("EditorTableSurvey"), t("EditorTableStatus"), t("EditorTableActions")].forEach(function (h) { hr.appendChild(el("th", { text: h })); });
  thead.appendChild(hr);
  table.appendChild(thead);
  var tbody = el("tbody");
  keys.forEach(function (key) {
    var tr = el("tr");
    var tdKey = el("td");
    tdKey.appendChild(el("strong", { text: key }));
    tr.appendChild(tdKey);

    var isOpen = openMap ? !!openMap[key] : true;
    var tdStatus = el("td");
    var statusSpan = el("strong", { text: isOpen ? t("EditorStatusOpen") : t("EditorStatusClosed") });
    tdStatus.appendChild(statusSpan);
    tr.appendChild(tdStatus);

    var tdActions = el("td");
    var open = el("input", { type: "button", value: isOpen ? t("EditorCloseNow") : t("EditorOpenNow") });
    open.onclick = function () {
      var v = isOpen ? "false" : "true";
      authPost("/editor/setmeta", { id: key, open: v }).then(function (j) {
        if (j.ok) {
          isOpen = !isOpen;
          statusSpan.textContent = isOpen ? t("EditorStatusOpen") : t("EditorStatusClosed");
          open.value = isOpen ? t("EditorCloseNow") : t("EditorOpenNow");
          setStatus("access-status", t("EditorUpdated") + " " + key, "ok");
        } else {
          setStatus("access-status", t("EditorErrorPrefix") + ": " + (j.error || (j.errors || []).join("; ")), "error");
        }
      });
    };
    var pw = el("input", { type: "button", value: t("EditorResultsPasswordBtn") });
    pw.onclick = function () {
      var v = window.prompt(t("EditorNewPasswordPrompt") + " " + key + ":");
      if (v === null) { return; }
      authPost("/editor/setmeta", { id: key, Password: v }).then(function (j) {
        setStatus("access-status", j.ok ? t("EditorPasswordUpdated") + " " + key : (t("EditorErrorPrefix") + ": " + (j.error || (j.errors || []).join("; "))), j.ok ? "ok" : "error");
      });
    };
    var dup = el("input", { type: "button", value: t("EditorDuplicate") });
    dup.onclick = function () {
      authPost("/editor/load", { id: key }).then(function (j) {
        if (!j.ok || !j.bundle) { setStatus("access-status", t("EditorErrorPrefix") + ": " + (j.error || t("EditorLoadFailed")), "error"); return; }
        var slug = window.prompt(t("EditorSlugForNew") + ":", "copy-of-" + key.toLowerCase().replace(/[^a-z0-9-]/g, ""));
        if (!slug) { return; }
        currentDraft = bundleToDraft(slug, j.bundle);
        renderMeta();
        renderPages();
        showEditor(true);
        saveDraft();
        setStatus("access-status", key + " " + t("EditorDuplicated") + " " + slug + " (not committed yet).", "ok");
      });
    };
    var dl = el("input", { type: "button", value: t("EditorDownloadZip") });
    dl.onclick = function () {
      authPost("/editor/download", { id: key }).then(function (j) {
        if (j._blob) {
          var a = document.createElement("a");
          a.href = URL.createObjectURL(j._blob);
          a.download = key + ".zip";
          a.click();
          URL.revokeObjectURL(a.href);
        } else {
          setStatus("access-status", t("EditorErrorPrefix") + ": " + (j.error || t("EditorDownloadFailed")), "error");
        }
      });
    };
    var del = el("input", { type: "button", value: t("EditorDelete") });
    del.onclick = function () {
      // First click never deletes: swap the actions for a type-the-key
      // confirmation. The confirm button stays disabled until the input
      // matches the survey key exactly, and Cancel restores the normal row.
      tdActions.innerHTML = "";
      tdActions.appendChild(el("div", { text: t("EditorDeleteTypeKey") }));
      var input = el("input", { type: "text", value: "" });
      var confirmBtn = el("input", { type: "button", value: t("EditorDeleteConfirmBtn") });
      confirmBtn.disabled = true;
      var cancel = el("input", { type: "button", value: t("EditorDeleteCancel") });
      input.oninput = function () { confirmBtn.disabled = input.value !== key; };
      cancel.onclick = function () { refreshCommitted(); };
      confirmBtn.onclick = function () {
        if (input.value !== key) { return; }
        authPost("/editor/delete", { id: key, confirm: input.value }).then(function (j) {
          if (j.ok) {
            setStatus("access-status", t("EditorDeleted") + " " + key, "ok");
          } else {
            setStatus("access-status", t("EditorErrorPrefix") + ": " + (j.error || (j.errors || []).join("; ")), "error");
          }
          refreshCommitted();
        });
      };
      tdActions.appendChild(input);
      tdActions.appendChild(document.createTextNode(" "));
      tdActions.appendChild(confirmBtn);
      tdActions.appendChild(document.createTextNode(" "));
      tdActions.appendChild(cancel);
    };
    [open, pw, dup, dl, del].forEach(function (b) { tdActions.appendChild(b); tdActions.appendChild(document.createTextNode(" ")); });
    tr.appendChild(tdActions);
    tbody.appendChild(tr);
  });
  table.appendChild(tbody);
  div.appendChild(table);
}

/* ---------- client-side zip (store, no compression) for draft download ---------- */

var CRC_TABLE = (function () {
  var t = new Uint32Array(256);
  for (var n = 0; n < 256; n++) {
    var c = n;
    for (var k = 0; k < 8; k++) { c = (c & 1) ? (0xEDB88320 ^ (c >>> 1)) : (c >>> 1); }
    t[n] = c >>> 0;
  }
  return t;
})();

function crc32(bytes) {
  var c = 0xFFFFFFFF;
  for (var i = 0; i < bytes.length; i++) { c = CRC_TABLE[(c ^ bytes[i]) & 0xFF] ^ (c >>> 8); }
  return (c ^ 0xFFFFFFFF) >>> 0;
}

function buildZip(files) {
  var encoder = new TextEncoder();
  var chunks = [];
  var central = [];
  var offset = 0;
  function u16(v) { return [v & 0xFF, (v >>> 8) & 0xFF]; }
  function u32(v) { return [v & 0xFF, (v >>> 8) & 0xFF, (v >>> 16) & 0xFF, (v >>> 24) & 0xFF]; }
  Object.keys(files).forEach(function (name) {
    var nameBytes = encoder.encode(name);
    var data = encoder.encode(files[name]);
    var crc = crc32(data);
    var local = [].concat(
      u32(0x04034b50), u16(20), u16(0), u16(0), u16(0), u16(0),
      u32(crc), u32(data.length), u32(data.length), u16(nameBytes.length), u16(0)
    );
    chunks.push(new Uint8Array(local), nameBytes, data);
    central.push({ name: nameBytes, crc: crc, size: data.length, offset: offset });
    offset += local.length + nameBytes.length + data.length;
  });
  var centralStart = offset;
  var centralBytes = [];
  central.forEach(function (e) {
    centralBytes.push(new Uint8Array([].concat(
      u32(0x02014b50), u16(20), u16(20), u16(0), u16(0), u16(0), u16(0),
      u32(e.crc), u32(e.size), u32(e.size), u16(e.name.length), u16(0), u16(0), u16(0), u16(0), u32(0),
      u32(e.offset)
    )), e.name);
  });
  var centralLen = 0;
  centralBytes.forEach(function (c) { centralLen += c.length; });
  var end = new Uint8Array([].concat(
    u32(0x06054b50), u16(0), u16(0), u16(central.length), u16(central.length),
    u32(centralLen), u32(centralStart), u16(0)
  ));
  var all = chunks.concat(centralBytes).concat([end]);
  var total = 0;
  all.forEach(function (c) { total += c.length; });
  var out = new Uint8Array(total);
  var pos = 0;
  all.forEach(function (c) { out.set(c, pos); pos += c.length; });
  return out;
}

/* ---------- init ---------- */

document.addEventListener("DOMContentLoaded", function () {
  var path = window.location.pathname;
  SERVER_PATH = path.substring(0, path.length - "editor.html".length).replace(/\/+$/, "");

  api("/editor/questiontypes").then(function (j) {
    if (!j.ok) { setStatus("access-status", t("EditorCanNotLoadTypes"), "error"); return; }
    formats = j.formats || [];
    pwMethods = j.passwordMethods || [];
    languages = j.languages || [];
    (j.types || []).forEach(function (t) { typeSchemas[t.name] = t; });

    function fillSelect(id, values, def) {
      var s = document.getElementById(id);
      s.innerHTML = "";
      values.forEach(function (v) {
        var o = el("option", { value: v, text: v });
        if (v === def) { o.selected = true; }
        s.appendChild(o);
      });
    }
    fillSelect("meta-language", languages, languages[0]);
    fillSelect("meta-pwmethod", pwMethods, pwMethods[0]);
    fillSelect("meta-startformat", formats, "markdown");
    fillSelect("meta-endformat", formats, "markdown");

    renderDraftList();
  });

  document.getElementById("btn-new").onclick = function () {
    var slug = document.getElementById("editor-slug").value.trim();
    if (!SLUG_RE.test(slug)) { setStatus("access-status", t("EditorInvalidSlug"), "error"); return; }
    currentDraft = newDraft(slug);
    renderMeta();
    renderPages();
    showEditor(true);
    saveDraft();
    setStatus("access-status", slug + " " + t("EditorNewDraftCreated"), "ok");
  };

  document.getElementById("btn-load-draft").onclick = function () {
    var slug = document.getElementById("editor-slug").value.trim();
    openDraft(slug);
  };

  document.getElementById("btn-list-committed").onclick = refreshCommitted;

  document.getElementById("btn-dismiss-success").onclick = function () {
    document.getElementById("commit-success").style.display = "none";
  };

  document.getElementById("btn-add-page").onclick = function () {
    if (!currentDraft) { return; }
    currentDraft.pages.push({ random: false, questions: [] });
    scheduleSave();
    renderPages();
  };

  ["box-meta", "box-pages"].forEach(function (id) {
    document.getElementById(id).addEventListener("input", function () { readMeta(); scheduleSave(); revalidateLive(); });
    document.getElementById(id).addEventListener("change", function () { readMeta(); scheduleSave(); revalidateLive(); });
  });
  document.getElementById("editor-slug").addEventListener("input", function () {
    if (currentDraft) { currentDraft.slug = document.getElementById("editor-slug").value.trim(); scheduleSave(); revalidateLive(); }
  });

  var liveTimer = null;
  function revalidateLive() {
    if (!currentDraft) { return; }
    if (liveTimer) { clearTimeout(liveTimer); }
    liveTimer = setTimeout(function () {
      if (document.getElementById("validation-errors").textContent) {
        showValidationErrors(validateDraft(currentDraft));
      }
    }, 400);
  }

  document.getElementById("btn-validate").onclick = function () {
    readMeta();
    saveDraft();
    if (!currentDraft) { return; }
    var errors = validateDraft(currentDraft);
    showValidationErrors(errors);
    if (errors.length) {
      setStatus("action-status", errors.length + " " + t("EditorValidationErrors"), "error");
      return;
    }
    var bundle = draftToBundle(currentDraft);
    api("/editor/validate", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(bundle)
    }).then(function (j) {
      if (j.ok) {
        setStatus("action-status", t("EditorValid"), "ok");
      } else {
        var errs = j.errors || [j.error];
        showValidationErrors(errs);
        setStatus("action-status", t("EditorServerValidationFail"), "error");
      }
    });
  };

  document.getElementById("btn-commit").onclick = function () {
    readMeta();
    saveDraft();
    if (!currentDraft) { return; }
    var errors = validateDraft(currentDraft);
    showValidationErrors(errors);
    if (errors.length) {
      setStatus("action-status", t("EditorFixErrorsBeforeCommit") + " " + errors.length + " " + t("EditorValidationErrors"), "error");
      return;
    }
    var bundle = draftToBundle(currentDraft);
    api("/editor/commit", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ user: document.getElementById("editor-user").value.trim(), pw: document.getElementById("editor-pw").value, slug: currentDraft.slug, files: bundle.files })
    }).then(function (j) {
      if (!j.ok) {
        var errs = j.errors || [j.error];
        showValidationErrors(errs);
        setStatus("action-status", t("EditorCommitFailed") + ": " + errs.join("; "), "error");
        return;
      }
      setStatus("action-status", t("EditorCommitted"), "ok");
      var success = document.getElementById("commit-success");
      success.style.display = "";
      document.getElementById("commit-key").textContent = j.key;
      document.getElementById("commit-url").href = j.url;
      document.getElementById("commit-results").href = SERVER_PATH + "/results.html";
      success.scrollIntoView();
      deleteDraft(currentDraft.slug);
      currentDraft = null;
      showEditor(false);
    });
  };

  document.getElementById("btn-close-survey").onclick = function () {
    readMeta();
    saveDraft(); // draft stays in localStorage
    currentDraft = null;
    showEditor(false);
    showValidationErrors([]);
    document.getElementById("commit-success").style.display = "none";
    setStatus("action-status", "", "");
    setStatus("access-status", t("EditorClosed"), "ok");
  };

  document.getElementById("btn-download-draft").onclick = function () {
    readMeta();
    if (!currentDraft) { setStatus("draft-status", t("EditorNoDraftOpen"), "error"); return; }
    var errors = validateDraft(currentDraft);
    if (errors.length) {
      showValidationErrors(errors);
      setStatus("draft-status", errors.length + " " + t("EditorDraftHasErrors"), "error");
    } else {
      setStatus("draft-status", "", "");
    }
    var bundle = draftToBundle(currentDraft);
    var zipBytes = buildZip(bundle.files);
    var a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([zipBytes], { type: "application/zip" }));
    a.download = currentDraft.slug + ".zip";
    a.click();
    URL.revokeObjectURL(a.href);
    if (!errors.length) { setStatus("draft-status", t("EditorDraftDownloaded"), "ok"); }
  };

  document.getElementById("btn-upload").onclick = function () {
    var f = document.getElementById("upload-zip").files[0];
    if (!f) { setStatus("draft-status", t("EditorChooseZipFirst"), "error"); return; }
    var fd = new FormData();
    fd.append("zip", f);
    fd.append("ignoreowner", document.getElementById("upload-ignoreowner").checked ? "true" : "false");
    api("/editor/upload", { method: "POST", body: fd }).then(function (j) {
      if (!j.ok || !j.bundle) {
        setStatus("draft-status", t("EditorUploadInvalid") + ": " + (j.errors || [j.error]).join("; "), "error");
        return;
      }
      var slug = window.prompt(t("EditorSlugForUploaded") + ":", "uploaded-survey");
      if (!slug) { return; }
      if (!SLUG_RE.test(slug)) { setStatus("draft-status", t("EditorInvalidSlug"), "error"); return; }
      currentDraft = bundleToDraft(slug, j.bundle);
      renderMeta();
      renderPages();
      showEditor(true);
      saveDraft();
      var errors = validateDraft(currentDraft);
      showValidationErrors(errors);
      setStatus("draft-status", t("EditorZipLoaded") + " " + slug + " (not committed).", "ok");
    });
  };
});
