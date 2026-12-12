# Design: Questionnaire Editor (in-app, commit-once)

## 1. Goals

- Provide a UI inside the existing questiongo binary so questionnaires can be created without hand-writing JSON.
- **Commit-once semantics:** a survey is committed exactly once. Afterwards it is immutable — not modifiable through the editor, and (as additional safety) read-only on disk.
- Drafts (work in progress) are stored **only in the browser's localStorage**, never on the server.
- Users can **download** a questionnaire as a ZIP and **upload** a ZIP; every upload is **validated server-side** before it is accepted.
- Committing requires **authentication**: a list of editor passwords configured by the admin in `config.json` (same pattern as `ReloadPasswords` / result-access passwords).

## 2. Non-goals

- Editing a committed survey (undefined behaviour once answers exist, per project assumptions; the editor therefore never offers it — only "duplicate as new").
- Migrating or preserving answers across edits.
- A public REST API for external tools.
- Changing the JSON format. It stays backwards-compatible; the editor serializes exactly the structs `LoadQuestionnaire` reads, so its output is valid for the current and all future versions.

## 3. Architecture overview

The editor lives inside the existing Go server (`net/http`, `html/template`, embedded static assets). No second service, no new runtime dependencies. All state-changing operations reuse the existing password-method registry and the existing reload mechanism.

```
browser (editor SPA-ish page, vanilla JS)
   │  drafts ⇄ localStorage (per survey key) — purely client-side, download of a draft
   │  as ZIP is always possible, no server involved, no auth
   │  POST bundle/zip + password
   ▼
endpoint                  method  auth     purpose
/editor.html              GET     no       editor UI
/editor/questiontypes     GET     no       JSON: question types + field schemas, formats, languages, password methods
/editor/committed         POST    yes      JSON: list of committed survey keys visible to this user (section 4.1)
/editor/load              POST    yes      form (pw, id) → bundle of a committed survey as JSON, for "Duplicate as new"
/editor/setmeta           POST    yes      form (pw, id, + whitelisted fields) → changes ONLY whitelisted metadata of a committed survey (section 7)
/editor/validate          POST    no       JSON bundle or zip → validation errors (no write)
/editor/upload            POST    no       multipart zip → validated bundle as JSON (loads into editor as draft)
/editor/download          POST    yes      form (pw, id) → zip of committed survey [zip contains the results-password hash]
/editor/commit            POST    yes      form (pw, slug, files) → writes, validates, reloads, returns final key
```

## 4. Configuration & authentication

New optional fields in `config.json` (parsed in `main.go`'s `Config`):

```json
"EditorPasswordsMethod": "plain",
"EditorPasswords": ["..."]
```

- `EditorPasswords` is a **list of passwords**, mirroring `ReloadPasswords`; any listed password authorizes commit/download. The method reuses `registry.ComparePasswords` (plain, bcrypt, ...).
- If unset/empty, committing is disabled (HTTP 501, same as `reloadingDisabled`).
- Only the admin sets these, exactly like result-access passwords.
- Failed attempts are logged when `LogFailedLogin` is true (IP via `helper.GetRealIP`), consistent with `resultsHandle`/`reloadHandle`.
- Like the existing password POSTs (`results.html`, `reload.html`), the password travels in the POST body; the editor follows the same pattern.

### 4.1 Light user management

Each entry in `EditorPasswords` may optionally carry a username as a prefix:

```json
"EditorPasswordsMethod": "bcrypt",
"EditorPasswords": ["alice:$2a$...", "bob:$2a$..."]
```

The stored value is `<username>:<secret>`; the username is split off before `ComparePasswords` is called (with `plain`, e.g. `"alice:secret"`). Entries without a prefix are ownerless system passwords.

- At commit time the server records which entry matched and stores the username in a **sidecar file `.owner`** inside the committed directory (written before the chmod; ignored by `LoadAllQuestionnaires`, which only looks for `questionnaire.json`).
- `/editor/committed` and `/editor/load` return only surveys **owned by the authenticated user**. **Ownerless surveys (all pre-existing surveys created before this feature) are never listed to regular users** — survey names and questions may be confidential. They are visible only to the optional `EditorAdmin` user, and only if `EditorAdmin` is configured. Answering, results, and CSV export of those surveys are of course unaffected; only the editor hides them.
- This is deliberately "light": no accounts, no sessions, no registration — the admin-managed password list *is* the user database.
- Passwords are sent on every authenticated POST (stateless, consistent with the rest of the app); the client keeps the password in memory for the session only.

## 5. Survey keys

The survey key is both the URL id (`<ServerPath>/<key>`) and the data-folder name.

- The user chooses a **slug**: lowercase `[a-z0-9][a-z0-9-]*`, max 64 chars.
- The server prepends a random **6-character prefix from `[A-Z0-9]`** (collision avoidance).
- Final key: `<PREFIX>-<slug>` (e.g. `AB3X9K-my-survey`).
- Uniqueness is checked against both the loaded `questionnaires` map and existing directories in `DataFolder`; on collision the server generates a new prefix.
- The prefix is returned to the client after a successful commit, together with the public URL.

## 6. Commit flow (the critical path)

1. Client assembles an in-memory **file bundle**: `questionnaire.json`, one `<name>.json` per question, `start`/`end` files — exactly the layout `LoadAllQuestionnaires` expects.
2. Client POSTs `pw`, `slug`, and the bundle (multipart) to `/editor/commit`.
3. Server:
   1. Verify `pw` against `EditorPasswords` → 403 on failure (logged).
   2. Validate slug, generate prefix, check uniqueness → 409 on collision/invalid.
   3. Write bundle to a temp dir `DataFolder/.tmp-<key>-<rand>/` (filenames sanitized: no `..`, no absolute paths, no path separators), including a `.owner` sidecar file with the username of the matched password entry (section 4.1).
   4. **Validate by calling the real `LoadQuestionnaire(tmpdir, .../questionnaire.json, key)`** — the exact loader used in production, so all its checks (IDs without `_`, unique IDs, known types, page randomisation constraints, translation availability) apply and its error messages are returned verbatim to the client.
   5. On validation failure: delete temp dir, return 400 with the error list. Nothing is reloaded.
   6. On success: `os.Rename` temp dir → `DataFolder/<key>/` (atomic on same filesystem); `chmod` the directory `0555` and all files `0444` **except `questionnaire.json`, which stays `0644`** (it must remain writable for the single permitted post-commit change, the `Open` flag — section 7); reload questionnaires via the same code path as `reloadHandle`; return 200 with final key + URL.
4. The client then clears the localStorage draft for that slug and shows the public URL.

Atomicity note: because the questionnaire only becomes visible via the reload step, a crash between rename and reload leaves files on disk that are picked up at next server start — acceptable and consistent with current behaviour.

## 7. Immutability after commit — with a whitelist of permitted metadata changes

- The editor loads the committed-keys list from `POST /editor/committed` (**requires an editor password** — survey names and questions may be confidential); the list is scoped to the authenticated user, and ownerless surveys only to `EditorAdmin` (section 4.1).
- A committed survey can **never** be opened for editing. The editor shows it read-only and offers **"Duplicate as new"**, which fetches the bundle via `POST /editor/load` (also password-protected, restricted to surveys visible to the user) and loads it into a fresh draft under a **new slug** — committing it then naturally requires a new key and the password again.
- **The only permitted changes to a committed survey are whitelisted metadata fields** via `POST /editor/setmeta` (form fields `pw`, `id`, plus any of the whitelisted fields):
  1. verify `pw`, check the survey is visible to that user (own or admin-visible);
  2. read `data/<id>/questionnaire.json`, unmarshal into a generic map, apply **only** keys from the whitelist, marshal back (all other fields are preserved untouched);
  3. validate the *resulting full questionnaire* by running `LoadQuestionnaire` on a temp copy — this enforces e.g. that `PasswordMethod` is a registered method — and only then overwrite the file, reload questionnaires, return 200. If validation fails, the file is **not** modified (400 with the loader errors);
  4. this is why `questionnaire.json` stays `0644` while all other files are `0444` and the directory `0555` (section 6).

### 7.1 Field classification of `questionnaire.json`

Changeable via `/editor/setmeta` — deliberately conservative: only fields that act as access gates or closed-page display text and that cannot alter the survey experience or stored answers in any way:

| field | why it is safe |
|---|---|
| `Open` | access gate only |
| `Password`, `PasswordMethod` | results-access control only; answers are keyed by questionnaire/question IDs, not by the password |
| `Contact` | display text on the closed page only |

Immutable (everything else — survey content, structure, and behaviour — the core of commit-once):

| field | why |
|---|---|
| `Pages` (and all question JSON files) | question structure; changing it after answers exist is undefined behaviour |
| `Start`, `StartFormat`, `End`, `EndFormat` | start/end page content |
| `Language` | changes all UI/validation strings and result labels — significant visible change |
| `ShowProgress`, `AllowBack` | change the participant-facing behaviour of the running survey |
| `RandomOrderPages`, `DoNotRandomiseFirstNPages`, `DoNotRandomiseLastNPages` | change page order for future participants — can invalidate the questionnaire's intended design |

Note: `Language`, `ShowProgress`, `AllowBack`, and the randomisation flags would be *data*-safe (stored entries are raw answer IDs/values; verified that no question type uses `Translation` in `GetDatabaseEntry`), but they significantly change the survey, so they are not editable after commit.

- All other files on disk are `chmod 0444` / dir `0555` as a second layer of safety.
- Result access, CSV export, and answering are unaffected.
- Caveat: timed CSV-download tokens stay valid for up to 1 hour after a `Password` change (existing `auth.GetStringsTimed` behaviour).

## 8. Drafts in localStorage

- One draft per survey slug: key `questiongo.editor.draft.<slug>`, value = JSON `{ meta, pages, files }`.
- Autosaved (debounced) on every change; restored when the editor is opened with that slug.
- The editor start view lists all stored drafts (`questiongo.editor.index`) with options to open, **download as ZIP** (generated entirely client-side from the localStorage draft — **always possible, no server round-trip, no auth**), or delete.
- Drafts never touch the server; only `/editor/commit` writes to disk. Conversely, loading any *existing (committed)* survey always requires an editor password (section 7).

## 9. ZIP upload / download

- **Download**: two distinct paths.
  - *Draft download* (localStorage): client-side ZIP generation, always available, no auth (section 8).
  - *Committed survey download* (`POST /editor/download`, form fields `pw`, `id`): requires an editor password — the bundle contains `questionnaire.json` with the results-password hash, so it must not be public. Returns `<key>.zip` containing the questionnaire directory contents with `questionnaire.json` at the ZIP root (dotfiles such as `.owner` are excluded). Only surveys visible to the authenticated user (section 4.1) can be downloaded.
- **Upload** (`POST /editor/upload`, multipart zip): server extracts to a temp dir with protections:
  - reject absolute paths and `..` (zip-slip), reject nested roots — `questionnaire.json` must be at ZIP root;
  - cap entry count and total uncompressed size (new constant, e.g. 25 MB, since bundles can exceed `maxRequestBodySize`);
  - then run the same `LoadQuestionnaire` validation as commit.
- On success the bundle is returned as JSON and loaded into the editor **as a draft under a new slug** — uploading never commits. Validation errors are returned as a list (HTTP 400).

## 10. Editor UI & question-type schemas

- `template/editor.html` + JS/CSS under `static/editor/` (covered by the existing `//go:embed static`).
- The client fetches `/editor/questiontypes`: the server enumerates the registry and returns, per question type, a **field schema** (name, label, type, required, options). To make this possible, the `registry` package gains an optional metadata registration alongside `RegisterQuestionType` (e.g. `RegisterQuestionTypeInfo(name, schema)`); each package in `question/` declares its fields once. This keeps UI and loader in sync — the editor can never lag behind the server, unlike a standalone tool.
- The UI renders: metadata form (language, contact, open, results password + method, start/end text + format, randomisation/progress/back flags), page list, per-question editors chosen by type, live validation via `/editor/validate`, and commit/download/upload/duplicate actions.
- Markdown preview uses the existing `format` registry server-side with `helper.SanitiseString`, same as start/end pages.

## 11. Code changes (planned)

- `main.go`: add `EditorPasswordsMethod`, `EditorPasswords` to `Config`; `editorDisabled` flag when empty.
- `editor.go` (new, package main): the six handlers above; factor the reload logic out of `reloadHandle` into a shared `reloadQuestionnaires()`.
- `registry/registry.go`: optional question-type metadata registration + getter.
- `question/*.go`: register field schemas for their types.
- `template/editor.html`, `static/editor/*`: UI.
- `server.go`: register `/editor/...` routes in `initialiseServer`.

## 12. Security summary

- Commit / committed-list / load / download gated by the admin-configured password list; failures logged (`LogFailedLogin`). Upload and validate are unauthenticated but write nothing to disk.
- Committed surveys are visible per user (owner in `.owner` sidecar; optional `EditorAdmin` sees all). **Ownerless surveys are never shown to regular users** — survey names and questions may be confidential. Survey names and bundles of other users are not disclosed.
- Zip-slip and size/count caps on upload; path sanitization on commit.
- Validation via the production loader — invalid bundles can never reach `DataFolder` permanently (temp dir is removed on failure).
- No secrets in URLs; passwords only in POST bodies (consistent with the existing results/reload endpoints).
- After commit only `questionnaire.json` stays writable (for whitelisted metadata changes via `/editor/setmeta`, validated by the production loader before every write); all other files are read-only on disk; the editor never re-opens committed surveys for editing.
- Draft download from localStorage is client-side only and requires no auth (it contains no server-side data).

## 13. Verification plan

- `go build ./...` and `go vet ./...`.
- Manual end-to-end: create draft → autosave survives reload → draft ZIP download works with no auth → validate → commit with wrong password (403) → commit with correct password (200, `.owner` written, only `questionnaire.json` writable) → survey reachable at `/<KEY>` → committed slug cannot be edited → `/editor/setmeta` changes `Open`/`Password`/`PasswordMethod`/`Contact` (whitelisted) and is rejected when trying to change `Pages` or `Language` (file unmodified) → `/editor/committed` with alice's password lists only alice's surveys and **no ownerless ones** → duplicate works for own survey, 403 for bob's and for ownerless → download zip (auth) → modify → upload (400 with loader errors) → fix → upload OK → commit under new key.
- Regression: existing answering/results/CSV/reload flows unchanged.
