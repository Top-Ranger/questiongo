# Design & Implementation: Questionnaire Editor (in-app, commit-once)

Status: implemented in PR #12 and refactored in PR #14 (both merged). This document describes the design decisions **and** the implementation as built.

## 1. Goals

- Provide a UI inside the existing questiongo binary so questionnaires can be created without hand-writing JSON.
- **Commit-once semantics:** a survey is committed exactly once. Afterwards it is immutable — not modifiable through the editor, and (as additional safety) read-only on disk except `questionnaire.json`.
- Drafts (work in progress) are stored **only in the browser's localStorage**, never on the server.
- Users can **download** a questionnaire as a ZIP and **upload** a ZIP; every upload is **validated server-side** with the production loader before it is accepted.
- Committing and all access to committed surveys require **authentication**: a list of `username:secret` entries configured by the admin in `config.json` (same pattern as `ReloadPasswords` / result-access passwords).

## 2. Non-goals

- Editing a committed survey (undefined behaviour once answers exist, per project assumptions; the editor therefore never offers it — only "Duplicate as new").
- Migrating or preserving answers across edits.
- A public REST API for external tools.
- Changing the JSON format. It stays backwards-compatible; the editor serializes exactly the structs `LoadQuestionnaire` reads, so its output is valid for the current and all future versions.

## 3. Architecture overview

The editor lives inside the existing Go server (`net/http`, `html/template`, embedded assets via `//go:embed template static font js css`). No second service, no new runtime dependencies. All state-changing operations reuse the password-method registry and the reload mechanism (factored out of `reloadHandle` into `reloadQuestionnaires()`).

**Filesystem abstraction:** `LoadQuestionnaire(fsys fs.FS, path, file, key)` and `LoadAllQuestionnaires(fsys fs.FS, dataPath)` read through `io/fs`, not `os`. The server loads from disk via `os.DirFS(config.DataFolder)`; the editor validates bundles **in memory** via stdlib `fstest.MapFS`, so `/editor/validate`, `/editor/upload`, `/editor/commit` and `/editor/setmeta` never write temp directories just to run the loader. Uploaded zips can also be read directly as `fs.FS` — on Go 1.26 `*zip.Reader` implements `fs.FS` (verified by compile check), with `fs.Sub` stripping a single root folder. No external in-memory-fs package is needed.

```
browser (template/editor.html + js/editor.js, vanilla JS, no dependencies)
   │  drafts ⇄ localStorage (per survey slug) — purely client-side; draft ZIP download
   │  is always possible, no server involved, no auth
   │  POST user + pw (+ bundle/zip)
   ▼
endpoint                  method  auth        purpose
/editor.html              GET     no          editor UI (template/editor.html)
/editor/questiontypes     GET     no          JSON: question-type schemas (name, fields with label/type/required/hint/default), formats, password methods, languages
/editor/committed         POST    user+pw     JSON: keys + open state of committed surveys visible to this user (§4.1)
/editor/load              POST    user+pw     form (id) → bundle of a committed survey as JSON, for "Duplicate as new"
/editor/setmeta           POST    user+pw     form (id, open|Password|PasswordMethod|Contact) → whitelisted metadata change (§7)
/editor/delete            POST    user+pw     form (id, confirm=id) → close, delete answers, tombstone key (§14)
/editor/validate          POST    no          JSON bundle → loader validation errors (no write)
/editor/upload            POST    no          multipart zip (+ ignoreowner) → validated bundle as JSON, loads as draft only
/editor/download          POST    user+pw     form (id) → zip of committed survey [zip contains the results-password hash]
/editor/commit            POST    user+pw     JSON {user, pw, slug, files} → writes, validates, reloads, returns final key + URL
```

Auth fields are `user` and `pw` in the POST body (form or JSON); no secrets in URLs, consistent with the existing results/reload endpoints.

## 4. Configuration & authentication

New optional fields in `config.json` (parsed in `main.go`'s `Config`); example config ships with:

```json
"EditorPasswordsMethod": "plain",
"EditorPasswords": ["alice:editor", "bob:editor"],
"EditorAdmin": "alice"
```

- Each entry is `<username>:<secret>`; the username is split off before `registry.ComparePasswords` is called (method from `EditorPasswordsMethod`: plain, bcrypt, ...).
- **The client submits `user` + `pw`, and the server only compares the password against the entry whose username matches** (`verifyEditorPassword`). Users are therefore distinguished by username even when their passwords are equal — an earlier version matched any entry and would have identified everyone as the first matching user.
- If unset/empty, the editor's mutating endpoints are disabled (HTTP 501, same as `reloadingDisabled`).
- Only the admin sets these — the password list *is* the user database. Failed attempts are logged when `LogFailedLogin` is true.

### 4.1 Light user management

- At commit time the server records the matched username in a **sidecar file `.owner`** inside the committed directory (written before the chmod; ignored by `LoadAllQuestionnaires`, which only looks for `questionnaire.json`).
- `/editor/committed`, `/editor/load`, `/editor/download`, `/editor/setmeta` return/allow only surveys **owned by the authenticated user**. **Ownerless surveys (all pre-existing surveys) are never shown to regular users** — survey names and questions may be confidential; they are visible only to `EditorAdmin` if configured. Answering, results, and CSV export of those surveys are unaffected.
- No accounts, sessions, or registration; the password is sent on every authenticated POST and kept in memory by the client only.

## 5. Survey keys

The survey key is both the URL id (`<ServerPath>/<key>`) and the data-folder name.

- User-chosen **slug**: `^[a-z0-9][a-z0-9-]{0,63}$`.
- Server prepends a random **6-char prefix from `[A-Z0-9]`**; final key `<PREFIX>-<slug>` (e.g. `AB3X9K-my-survey`). Uniqueness is checked against the loaded map and existing directories; up to 10 prefix attempts.

## 6. Commit flow (the critical path)

1. Client assembles an in-memory **file bundle**: `questionnaire.json`, one `<questionid>.json` per question, `start.txt`/`end.txt` — exactly the layout `LoadAllQuestionnaires` expects.
2. Client POSTs JSON `{user, pw, slug, files}` to `/editor/commit` (body limit 25 MB).
3. Server:
   1. verify `user`+`pw` → 403 (logged);
   2. validate slug, generate prefix, check uniqueness;
   3. **validate in memory by calling the real `LoadQuestionnaire(fstest.MapFS(files), ".", "questionnaire.json", key)`** — all production checks apply (IDs without `_`, unique IDs, known types/formats, randomisation constraints, translation) and its error messages are returned verbatim; on failure: 400 with errors, nothing written;
   4. on success: write bundle to `DataFolder/.tmp-commit-*/` (filenames must match `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`; `questionnaire.json` required), plus `.owner` with the username; `os.Rename` into `DataFolder/<key>/`; `chmod` dir `0555`, all files `0444` **except `questionnaire.json` = `0644`** (§7); reload questionnaires; return 200 with key + URL.
4. Client deletes the localStorage draft for that slug and shows a prominent success notice (app palette `--contra-light`/`--contra-dark`) with the survey URL and the results page link.

## 7. Immutability after commit — whitelisted metadata changes only

- Committed surveys are never opened for editing; the editor offers read-only view + **"Duplicate as new"** (`/editor/load` → fresh draft under a new slug).
- The only permitted post-commit changes go through `POST /editor/setmeta`, whitelist: **`Open`, `Password`, `PasswordMethod`, `Contact`**.
  - `open` must be exactly `true`/`false` (anything else → 400, file untouched);
  - the resulting `questionnaire.json` is validated **in memory** with `LoadQuestionnaire` (bundle map + overridden `questionnaire.json` in an `fstest.MapFS`) **before** the real file is overwritten; only then reload.
  - `questionnaire.json` therefore stays `0644`; everything else `0444`, dir `0555`.

### 7.1 Field classification of `questionnaire.json`

Changeable via `/editor/setmeta` (access gates / closed-page text only):

| field | why safe |
|---|---|
| `Open` | access gate only |
| `Password`, `PasswordMethod` | results-access control; answers are keyed by questionnaire/question IDs, not the password |
| `Contact` | display text on the closed page only |

Immutable (survey content/structure/behaviour — the core of commit-once):

| field | why |
|---|---|
| `Pages` + all question JSON files | question structure; undefined behaviour after answers exist |
| `Start`, `StartFormat`, `End`, `EndFormat` | start/end page content (file names are not fixed — whatever `questionnaire.json` references is used) |
| `Language` | changes all UI/validation strings and result labels |
| `ShowProgress`, `AllowBack` | change participant-facing behaviour of the running survey |
| `RandomOrderPages`, `DoNotRandomiseFirstNPages`, `DoNotRandomiseLastNPages` | change page order for future participants |

(The last four groups would be *data*-safe — verified that no question type uses `Translation` in `GetDatabaseEntry` — but they significantly change the survey, so they stay immutable.)

Caveat: timed CSV-download tokens stay valid up to 1 hour after a `Password` change (existing `auth.GetStringsTimed` behaviour).

## 8. Drafts in localStorage

- One draft per slug: `questiongo.editor.draft.<slug>` = `{meta, pages}`; index in `questiongo.editor.index`. Autosaved (debounced 500 ms) on every change.
- Start view lists drafts with open/delete; **draft ZIP download is fully client-side** (hand-rolled store-only ZIP with CRC32 in `js/editor.js`) — always possible, no auth.
- **"Close this survey"** (Actions box) saves the draft, hides the editor UI, and deliberately keeps the draft in localStorage.
- Drafts never reach the server before commit; loading any committed survey always requires user+pw.

## 9. ZIP upload / download

- **Download committed survey** (`/editor/download`, user+pw): `<key>.zip`, files at ZIP root, dotfiles (`.owner`) excluded; visibility-checked.
- **Upload** (`/editor/upload`, multipart `zip` + `ignoreowner`):
  - accepts files at ZIP root **or inside a single top-level folder** (as produced by zipping a whole directory); the root folder is derived from the location of `questionnaire.json` itself;
  - zip-slip protection (reject absolute paths, `..`, `\`); caps: 256 entries, 25 MB uncompressed;
  - junk entries are skipped: any path segment starting with `.` (covers `.DS_Store`, `.owner`) and `__MACOSX`. If `ignoreowner=false` is sent explicitly, dotfiles are an error instead; `ignoreowner` defaults to true when absent (easy transfers; ownership is always reassigned to the committing user);
  - the extracted bundle is validated **in memory** with the production loader (`fstest.MapFS`; the zip itself can also be read as `fs.FS` via `*zip.Reader` + `fs.Sub` for the root folder), then returned as JSON and loaded **as a draft under a new slug** — uploading never commits. Errors → 400 with the loader messages.

## 10. Editor UI & question-type schemas

House style: header/footer without logo, alternating grey `.flex-item` boxes (max-width 700px), all colors from the `:root` palette (`--primary-colour`, `--contra-light`, `--contra-dark`, `--table-*`), pure HTML inputs.

- `/editor/questiontypes` serves schemas from the registry: `QuestionTypeInfo{Name, Fields}` where each `QuestionField` has `name/label/type/required/hint/default`. Field types: `bool`, `text`, `textarea`, `number`, `date`, `format` (dropdown of registered formats), `stringlist`, `weekdaylist` (checkboxes), `timelist`, `datelist`, `pairlist` (`id | text` per line), `triplelist` (`id | low | high`, bipolar matrix). Each package in `question/` registers its schema next to `RegisterQuestionType`, so the UI can never drift from the loader.
- Defaults: format fields default to **markdown**; numeric defaults come from the schema (text lines=5, optional-text rows=3, number step=1, range 0/10/1/5).
- Layout: pages are boxes with `<h2>Page N</h2>` (light background, dark border) containing question boxes (uniform grey, type shown as a badge); questions can be reordered with ↑/↓ buttons or "move to page" select+button (mouse and touch — HTML5 drag-and-drop is mouse-only, deliberately not used); new question IDs are the smallest free `qN` across the whole draft.
- Client-side validation (`validateDraft`) runs before Validate/Commit: slug format, non-empty password/contact/start/end, ≥1 page with ≥1 question, question IDs unique and `_`-free, required schema fields, integer numbers, pairlist/triplelist ID uniqueness, range min≤max & step≥1, appointment date order and `HH:MM`/`notime` entries. Invalid fields are highlighted; errors listed; server validation still runs afterwards.
- Committed surveys are shown as a **table** (Survey / Status / Actions) using the app's table styles; status toggles open/closed in place; actions: open/close toggle, results password, duplicate as new, download ZIP.

## 11. Code layout (as implemented)

- `main.go`: `Config` gains `EditorPasswordsMethod`, `EditorPasswords`, `EditorAdmin`, `editorDisabled`.
- `editor.go` (new, package main): all `/editor/*` handlers, `verifyEditorPassword`, bundle/zip helpers, `copyDir`.
- `server.go`: route registration, editor template, shared `reloadQuestionnaires()`.
- `registry/registry.go`: `QuestionTypeInfo`/`QuestionField` (+`hint`, `default`), `RegisterQuestionTypeInfo`, `GetQuestionTypeInfos`, `GetFormatTypeNames`, `GetPasswordMethodNames`.
- `question/*.go`: schema registration per type.
- `translation/translation.go`: `GetLanguages()`.
- `template/editor.html`, `js/editor.js`, `css/editor.css`.
- `editor_test.go`: end-to-end `TestEditorFlow` via httptest, plus `TestLoadQuestionnaireFromFS` (loader on `fstest.MapFS`, on a `*zip.Reader` used as `fs.FS` with `fs.Sub`, and `LoadAllQuestionnaires` on a MapFS).

## 12. Security summary

- Commit / committed / load / download / setmeta gated by user+pw against the admin-configured list; failures logged (`LogFailedLogin`). Upload and validate are unauthenticated but write nothing permanent.
- Per-user visibility via `.owner`; ownerless surveys admin-only; other users' names/bundles never disclosed.
- Zip-slip, junk-entry, size/count caps on upload; filename sanitization on commit.
- Validation always via the production loader; invalid bundles never reach `DataFolder` permanently.
- No secrets in URLs; passwords only in POST bodies.
- After commit only `questionnaire.json` is writable, and every write to it goes through the whitelist + loader validation; all other files are read-only; the editor never re-opens committed surveys for editing.
- Caveat: during a setmeta change the committed directory is briefly made owner-writable (`0755`) so the new `questionnaire.json` can be written to a temp file and atomically renamed into place; the directory is restored to `0555` immediately afterwards. setmeta requests are serialized by a mutex, so this window never overlaps another setmeta write.
- Note on pre-existing (ownerless) surveys: running setmeta on such a survey also normalises its directory to `0555` (files to `0444`, `questionnaire.json` to `0644`), matching committed surveys. This is intended: after answers exist, changing anything except the whitelisted metadata in `questionnaire.json` is undefined behaviour, so external tooling must not rely on those directories staying writable.
- Draft download from localStorage is client-side only, no auth, no server-side data.
- All editor API endpoints are rate-limited per IP (token bucket, 1 req/s with burst 60, bounded tracking of 4096 IPs with scheduled idle purge). Effective limiting assumes the loopback-only deployment sits behind a trusted reverse proxy that overwrites `Forwarded`/`X-Forwarded-For`; failed logins are logged (`LogFailedLogin`) so external banning tools (e.g. gerberos) can act on them.
- Live validation while editing runs purely client-side; the server-side `/editor/validate` is only called for explicit user actions (validate button, ZIP upload), so the rate limit does not throttle normal editing.
- `/editor/delete` is rate-limited like the other editor endpoints and additionally requires `confirm == id`, is serialized with setmeta via `editorDirLock`, and drains in-flight answer submissions via `answersLock` before `DeleteData` runs (§14).

## 13. Verification

- `go build ./...`, `go vet ./...`, `gofmt -l .` clean; `node --check js/editor.js`.
- `go test -run TestEditorFlow .` (editor_test.go): editor page renders, questiontypes, validate (good/bad), commit auth (wrong pw, unknown user, bad slug), file permissions + `.owner`, bob-with-same-password identified as bob, per-user committed lists (ownerless admin-only), load/setmeta forbidden for others, setmeta whitelist applied + strict `open` + rejected `PasswordMethod` leaves file unmodified, download zip contents, upload roundtrip, user-style root-folder zip, macOS-junk zip, `.owner` with `ignoreowner=false` rejected, zip-slip rejected.
- Manual browser pass recommended for the UI (not covered by the Go test).

## 14. Deleting surveys

Status: implemented (PR #18).

### 14.1 Semantics

Deletion of a committed survey happens in this exact order:

1. **Close** the questionnaire (`Open=false` in `questionnaire.json`, atomic write + reload) so no new answers come in.
2. **Delete all current answers** via a new `DeleteData(questionnaireID)` method on the `registry.DataSafe` interface, implemented by **all** data safes (`filesafe`, `sqlite`, `mysql`, `fileappend`).
3. **Delete the survey but reserve the key**: the directory `DataFolder/<key>` is kept as a *tombstone* — all files are removed and a `.deleted` marker (JSON: language, deletion time) is written. Because the directory still exists, `editorCommitHandle`'s existing `os.Stat` uniqueness check keeps the exact key reserved forever, so no new survey can ever overwrite a previously existing link. Only the exact key is reserved: the random 6-char prefix means users may freely create similar surveys under a new slug later.

Visitors of an old link get a localized "this survey has been deleted" page (404) in the survey's language (stored in the tombstone), instead of the generic "can not find questionnaire".

### 14.2 In-memory tombstones

Like questionnaires themselves, deleted questionnaires are held **in memory**: `reloadQuestionnaires()` additionally scans `DataFolder` for `.deleted` markers (`loadDeletedQuestionnaires`) and fills a `deletedQuestionnaires map[string]deletedQuestionnaire` (guarded by the same `questionnairesLock`). The old-link handler looks up this map — no disk reads per request, minimal RAM (one small struct per deleted survey).

### 14.3 Endpoint `POST /editor/delete`

- Registered next to the other `/editor/*` routes; handled by `editorDeleteHandle` in `editor.go`.
- Rate limited with the same per-IP token bucket as `/editor/validate` (`editorRateAllow`, 1 req/s, burst 60) as defence in depth; 429 on excess.
- POST only; auth via `editorRequireAuth`; visibility via `editorVisible` (owner or `EditorAdmin`); id must match `editorFilenameRegex`.
- **Accident resistance**: the request must carry `confirm` exactly equal to the survey `id`; anything else → 400, nothing touched. Requests serialized by the same mutex as setmeta (`editorDirLock`), so a setmeta can never interleave with the close/tombstone directory rewrite. Deleting an already deleted survey → 410 (for the admin; for others 403, since the tombstone no longer carries `.owner` to verify ownership).
- Flow: close (if still open) → `DeleteData` → tombstone the directory (chmod dance like setmeta, restore `0555` after) → `reloadQuestionnaires()`.
- **No lost-update race with in-flight answers**: `answerHandle` holds `answersLock` (read) from the `Open` check until `SaveData` returns; the delete takes `answersLock` (write) after the close-reload and before `DeleteData`, so it waits for all in-flight submissions and no answer can be written after the answers are deleted.

### 14.4 Editor UI

- New "Delete" button in the committed-surveys table, placed last in the actions column.
- **Panic resistance**: the first click does not delete. It swaps the row's actions for an inline confirmation — a text input ("type the survey key to confirm"), a **Confirm deletion** button that stays disabled until the input matches the key exactly, and a **Cancel** button that restores the normal row. The destructive action is thus never the "next" button of a dialog. The confirm POST sends `id` + `confirm=<typed key>`.

### 14.5 Translations

- New `QuestionnaireDeleted` string in `translation.Translation` + `en.json` / `de.json`, used for the old-link page.
- New editor strings for the delete flow (`EditorDeleteTypeKey`, `EditorDeleteConfirmBtn`, `EditorDeleteCancel`, `EditorDeleted`) in `en.json` / `de.json`.

### 14.6 Tests

`editor_test.go` (`TestEditorDelete`, `TestEditorDeleteWaitsForInFlightAnswers`): delete requires auth (403); non-owner/non-admin → 403; unknown id → 404; wrong/missing `confirm` → 400 with the survey untouched; repeat delete → 410; success path (answers gone from the datasafe, tombstone dir contains only `.deleted`, survey gone from the in-memory map and present in the tombstone map, old link serves the localized deleted page in en and de with 404, answer endpoint rejects with 404, the slug stays reusable with a fresh key, tombstones survive `reloadQuestionnaires()`); and the delete blocks while an answer submission holds `answersLock` and completes after it is released.
