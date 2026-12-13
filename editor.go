// SPDX-License-Identifier: Apache-2.0
// Copyright 2024 Marcus Soll
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	  http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"github.com/Top-Ranger/questiongo/helper"
	"github.com/Top-Ranger/questiongo/registry"
	"github.com/Top-Ranger/questiongo/translation"
	"golang.org/x/time/rate"
)

const editorMaxBodySize = 25 << 20 // 25 MB, bundles can be larger than answer posts
const editorMaxZipFiles = 256
const editorMaxZipSize = 25 << 20

var editorSlugRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var editorFilenameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

const editorPrefixChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// editorBundle is the file bundle of a questionnaire as exchanged with the editor UI.
// Keys are file names relative to the questionnaire directory, values the file contents.
type editorBundle struct {
	Files map[string]string `json:"files"`
}

type editorCommitRequest struct {
	User     string            `json:"user"`
	Password string            `json:"pw"`
	Slug     string            `json:"slug"`
	Files    map[string]string `json:"files"`
}

type editorJSONResponse struct {
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	Errors    []string        `json:"errors,omitempty"`
	Key       string          `json:"key,omitempty"`
	URL       string          `json:"url,omitempty"`
	Keys      []string        `json:"keys,omitempty"`
	Open      map[string]bool `json:"open,omitempty"`
	Bundle    *editorBundle   `json:"bundle,omitempty"`
	Types     interface{}     `json:"types,omitempty"`
	Formats   []string        `json:"formats,omitempty"`
	PwMethods []string        `json:"passwordMethods,omitempty"`
	Languages []string        `json:"languages,omitempty"`
}

type editorTemplateStruct struct {
	Translation     translation.Translation
	TranslationJSON template.JS
	ServerPath      string
}

// editorSetmetaWhitelist holds the only questionnaire.json fields changeable after commit.
var editorSetmetaWhitelist = map[string]bool{
	"Open":           true,
	"Password":       true,
	"PasswordMethod": true,
	"Contact":        true,
}

func editorWriteJSON(rw http.ResponseWriter, status int, v editorJSONResponse) {
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(v)
}

func editorDisabledResponse(rw http.ResponseWriter) {
	editorWriteJSON(rw, http.StatusNotImplemented, editorJSONResponse{OK: false, Error: "editor disabled"})
}

// verifyEditorPassword checks the given credentials against config.EditorPasswords.
// Entries may be "username:secret"; only the entry whose username matches the
// given user is compared, so different users are distinguished even when their
// passwords are equal. Entries without a prefix match only an empty username.
// Returns (username, false) if config disables the editor or nothing matches.
func verifyEditorPassword(user, pw string) (string, bool) {
	if config.editorDisabled {
		return "", false
	}
	for i := range config.EditorPasswords {
		entry := config.EditorPasswords[i]
		username := ""
		truth := entry
		if idx := strings.Index(entry, ":"); idx >= 0 {
			username = entry[:idx]
			truth = entry[idx+1:]
		}
		if username != user {
			continue
		}
		ok, err := registry.ComparePasswords(config.EditorPasswordsMethod, pw, truth)
		if err != nil {
			log.Printf("editor: error comparing editor password: %s", err.Error())
			continue
		}
		if ok {
			return username, true
		}
	}
	return "", false
}

// editorOwner returns the owner recorded in data/<key>/.owner ("" if none).
func editorOwner(key string) string {
	b, err := os.ReadFile(filepath.Join(config.DataFolder, key, ".owner"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// editorVisible reports whether the given user may see the committed survey.
// Own surveys always; ownerless surveys only for the configured admin.
func editorVisible(username, key string) bool {
	if username != "" && username == config.EditorAdmin {
		return true
	}
	owner := editorOwner(key)
	return owner != "" && owner == username
}

const editorRateLimit = rate.Limit(1)       // sustained editor requests per IP per second
const editorRateBurst = 60                  // max burst per IP (equivalent to the former 60/min)
const editorRateMaxTrackedIPs = 4096        // hard cap so the per-IP map can not grow unbounded
const editorRateIdlePurge = time.Hour       // entries idle this long are purged
const editorRatePurgeInterval = time.Minute // idle purge runs at most this often

type editorRateEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

var editorLimiterState = struct {
	sync.Mutex
	entries   map[string]*editorRateEntry
	lastPurge time.Time
}{entries: make(map[string]*editorRateEntry), lastPurge: time.Now()}

// editorPurgeLocked deletes entries idle for longer than editorRateIdlePurge.
// Caller must hold editorLimiterState's lock.
func editorPurgeLocked(now time.Time) {
	for k, e := range editorLimiterState.entries {
		if now.Sub(e.lastSeen) > editorRateIdlePurge {
			delete(editorLimiterState.entries, k)
		}
	}
	editorLimiterState.lastPurge = now
}

// editorRateAllow reports whether the IP may issue another editor API request.
// One token-bucket limiter (1 req/s, burst 60) per IP. To keep the map bounded
// without making every request pay a scan under the lock, idle entries are
// purged on a schedule (at most once per editorRatePurgeInterval), and the
// O(n) oldest-entry eviction runs only when a new IP is tracked while the map
// is at its cap. Requests from already-tracked IPs never scan.
// Failed logins are logged (if enabled) so external tools such as gerberos can ban offenders.
func editorRateAllow(r *http.Request) bool {
	ip := helper.GetRealIP(r)
	now := time.Now()
	editorLimiterState.Lock()
	defer editorLimiterState.Unlock()
	if now.Sub(editorLimiterState.lastPurge) >= editorRatePurgeInterval {
		editorPurgeLocked(now)
	}
	e, ok := editorLimiterState.entries[ip]
	if ok {
		e.lastSeen = now
		return e.limiter.AllowN(now, 1)
	}
	for len(editorLimiterState.entries) >= editorRateMaxTrackedIPs {
		oldest := ""
		var oldestSeen time.Time
		for k, v := range editorLimiterState.entries {
			if oldest == "" || v.lastSeen.Before(oldestSeen) {
				oldest = k
				oldestSeen = v.lastSeen
			}
		}
		if oldest == "" {
			break
		}
		delete(editorLimiterState.entries, oldest)
	}
	e = &editorRateEntry{limiter: rate.NewLimiter(editorRateLimit, editorRateBurst), lastSeen: now}
	editorLimiterState.entries[ip] = e
	return e.limiter.AllowN(now, 1)
}

func editorRateLimited(rw http.ResponseWriter) {
	rw.Header().Set("Retry-After", "1")
	editorWriteJSON(rw, http.StatusTooManyRequests, editorJSONResponse{OK: false, Error: "too many requests"})
}

// editorDirLock serializes requests that rewrite a committed survey directory
// (setmeta and delete): read → validate → atomic write/tombstone → reload must
// not interleave (concurrent requests would race on the chmod dance of
// writeQuestionnaireJSONAtomic/tombstoneDir and on the questionnaire.json content).
var editorDirLock sync.Mutex

// editorRequireAuth verifies the editor password of the request.
// On failure it logs (if enabled) and writes the error response; returns ("", false).
func editorRequireAuth(rw http.ResponseWriter, r *http.Request) (string, bool) {
	if config.editorDisabled {
		editorDisabledResponse(rw)
		return "", false
	}
	username, ok := verifyEditorPassword(r.PostFormValue("user"), r.PostFormValue("pw"))
	if !ok {
		if config.LogFailedLogin {
			log.Printf("Failed editor login from %s", helper.GetRealIP(r))
		}
		editorWriteJSON(rw, http.StatusForbidden, editorJSONResponse{OK: false, Error: "forbidden"})
		return "", false
	}
	return username, true
}

// editorCleanupTempDirs removes stale editor leftovers from the data folder,
// called once at application start: temp directories (".tmp-*", left behind
// by crashed requests) and ".questionnaire.json.tmp" files (left behind by a
// crash inside writeQuestionnaireJSONAtomic).
func editorCleanupTempDirs() {
	entries, err := os.ReadDir(config.DataFolder)
	if err != nil {
		log.Printf("editor: can not scan data folder for stale temp dirs: %s", err.Error())
		return
	}
	for i := range entries {
		name := entries[i].Name()
		path := filepath.Join(config.DataFolder, name)
		if !entries[i].IsDir() {
			continue
		}
		if strings.HasPrefix(name, ".tmp-") {
			if err := os.RemoveAll(path); err != nil {
				log.Printf("editor: can not remove stale temp dir %s: %s", name, err.Error())
			} else {
				log.Printf("editor: removed stale temp dir %s", name)
			}
			continue
		}
		if err := os.Remove(filepath.Join(path, ".questionnaire.json.tmp")); err == nil {
			log.Printf("editor: removed stale temp file %s/.questionnaire.json.tmp", name)
		}
	}
}

func editorHandle(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	t := translation.GetDefaultTranslation()
	jsonBytes, err := json.Marshal(t)
	if err != nil {
		log.Printf("editor: can not marshal translation: %s", err.Error())
		jsonBytes = []byte("{}")
	}
	tmpl := editorTemplateStruct{t, template.JS(jsonBytes), config.ServerPath}
	err = editorTemplate.Execute(rw, tmpl)
	if err != nil {
		log.Printf("editor: template error: %s", err.Error())
	}
}

func translateQuestionTypeInfos(infos []registry.QuestionTypeInfo, t translation.Translation) []registry.QuestionTypeInfo {
	jsonBytes, err := json.Marshal(t)
	if err != nil {
		return infos
	}
	var tMap map[string]string
	if json.Unmarshal(jsonBytes, &tMap) != nil {
		return infos
	}
	lookup := func(key string) string {
		if v, ok := tMap[key]; ok && v != "" {
			return v
		}
		return ""
	}
	out := make([]registry.QuestionTypeInfo, len(infos))
	for i, info := range infos {
		out[i] = info
		tkey := strings.ReplaceAll(info.Name, " ", "_")
		out[i].DisplayName = lookup("QT_" + tkey)
		for j, f := range out[i].Fields {
			out[i].Fields[j].Label = lookup("QF_" + tkey + "_" + f.Name)
			if out[i].Fields[j].Label == "" {
				out[i].Fields[j].Label = f.Label
			}
			if f.Hint != "" {
				out[i].Fields[j].Hint = lookup("QH_" + tkey + "_" + f.Name)
				if out[i].Fields[j].Hint == "" {
					out[i].Fields[j].Hint = f.Hint
				}
			}
		}
	}
	return out
}

func editorQuestionTypesHandle(rw http.ResponseWriter, r *http.Request) {
	t := translation.GetDefaultTranslation()
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{
		OK:        true,
		Types:     translateQuestionTypeInfos(registry.GetQuestionTypeInfos(), t),
		Formats:   registry.GetFormatTypeNames(),
		PwMethods: registry.GetPasswordMethodNames(),
		Languages: translation.GetLanguages(),
	})
}

// editorCommittedHandle returns the committed survey keys visible to the authenticated user.
func editorCommittedHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	username, ok := editorRequireAuth(rw, r)
	if !ok {
		return
	}
	questionnairesLock.RLock()
	keys := make([]string, 0, len(questionnaires))
	open := make(map[string]bool)
	for k, q := range questionnaires {
		keys = append(keys, k)
		open[k] = q.Open
	}
	questionnairesLock.RUnlock()
	visible := make([]string, 0, len(keys))
	visibleOpen := make(map[string]bool)
	for _, k := range keys {
		if editorVisible(username, k) {
			visible = append(visible, k)
			visibleOpen[k] = open[k]
		}
	}
	sort.Strings(visible)
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{OK: true, Keys: visible, Open: visibleOpen})
}

// editorLoadHandle returns the file bundle of a committed survey (for "Duplicate as new").
func editorLoadHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	username, ok := editorRequireAuth(rw, r)
	if !ok {
		return
	}
	id := r.PostFormValue("id")
	if !editorFilenameRegex.MatchString(id) {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "invalid id"})
		return
	}
	if !editorVisible(username, id) {
		editorWriteJSON(rw, http.StatusForbidden, editorJSONResponse{OK: false, Error: "forbidden"})
		return
	}
	bundle, err := readBundleFromDir(filepath.Join(config.DataFolder, id))
	if err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{OK: true, Bundle: bundle})
}

// readBundleFromDir reads all regular files of a questionnaire directory into a bundle.
// Dotfiles (e.g. .owner) are skipped.
func readBundleFromDir(dir string) (*editorBundle, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	b := &editorBundle{Files: make(map[string]string)}
	for i := range entries {
		name := entries[i].Name()
		if entries[i].IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		b.Files[name] = string(content)
	}
	return b, nil
}

// writeBundleToDir writes a bundle into dir, sanitizing file names.
// Returns an error on unsafe names or missing questionnaire.json.
func writeBundleToDir(dir string, files map[string]string) error {
	if _, ok := files["questionnaire.json"]; !ok {
		return fmt.Errorf("questionnaire.json missing")
	}
	for name := range files {
		if !editorFilenameRegex.MatchString(name) {
			return fmt.Errorf("unsafe file name %q", name)
		}
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			return err
		}
	}
	return nil
}

// validateBundle runs the production loader against an in-memory bundle.
func validateBundle(files map[string]string, key string) error {
	mfs := fstest.MapFS{}
	for name, content := range files {
		mfs[name] = &fstest.MapFile{Data: []byte(content)}
	}
	_, err := LoadQuestionnaire(mfs, ".", "questionnaire.json", key)
	return err
}

// editorValidateHandle validates a bundle (JSON body) without writing anything permanent.
func editorValidateHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(rw, r.Body, editorMaxBodySize)
	var req editorCommitRequest
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "bad request: " + err.Error()})
		return
	}
	if err := validateBundle(req.Files, "validate"); err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{err.Error()}})
		return
	}
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{OK: true})
}

// editorUploadHandle accepts a zip upload, validates it with the production loader,
// and returns the bundle as JSON so the client can load it as a draft.
func editorUploadHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(rw, r.Body, editorMaxZipSize)
	err := r.ParseMultipartForm(editorMaxZipSize)
	if err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "bad request: " + err.Error()})
		return
	}
	fh, _, err := r.FormFile("zip")
	if err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "missing zip file"})
		return
	}
	defer fh.Close()
	data, err := io.ReadAll(fh)
	if err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "can not read zip"})
		return
	}
	// "ignoreowner" defaults to true when absent (easy transfers); only an
	// explicit "false" makes dotfiles in the zip an error.
	ignoreDotfiles := r.PostFormValue("ignoreowner") != "false"
	files, err := extractZip(data, ignoreDotfiles)
	if err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{err.Error()}})
		return
	}
	if err := validateBundle(files, "upload"); err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{err.Error()}})
		return
	}
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{OK: true, Bundle: &editorBundle{Files: files}})
}

// extractZip safely extracts a zip from memory: no absolute paths, no "..",
// caps on file count and total uncompressed size. questionnaire.json must be at
// the root, optionally inside a single top-level folder (as produced when users
// zip a whole directory). Dotfiles (e.g. .owner) are stripped if ignoreDotfiles
// is true, otherwise their presence is an error.
func extractZip(data []byte, ignoreDotfiles bool) (map[string]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("not a zip file: %s", err.Error())
	}
	if len(zr.File) > editorMaxZipFiles {
		return nil, fmt.Errorf("too many files in zip (%d > %d)", len(zr.File), editorMaxZipFiles)
	}

	// First pass: validate names, skip junk (dotfiles anywhere, __MACOSX), and
	// anchor root detection on questionnaire.json: if it lives inside a single
	// top-level folder, that folder is stripped; otherwise files must be at root.
	names := make([]string, 0, len(zr.File))
	root := ""
	for _, f := range zr.File {
		name := f.Name
		if f.FileInfo().IsDir() {
			continue
		}
		if filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.Contains(name, "..") || strings.Contains(name, "\\") {
			return nil, fmt.Errorf("unsafe path in zip: %q", name)
		}
		segments := strings.Split(name, "/")
		junk := false
		for _, s := range segments {
			if strings.HasPrefix(s, ".") || s == "__MACOSX" {
				junk = true
			}
		}
		if junk {
			if !ignoreDotfiles {
				return nil, fmt.Errorf("zip contains dotfile %q - enable 'ignore .owner' or remove it", name)
			}
			continue
		}
		names = append(names, name)
		if name == "questionnaire.json" {
			root = ""
		} else if strings.HasSuffix(name, "/questionnaire.json") {
			root = strings.TrimSuffix(name, "/questionnaire.json")
		}
	}

	total := int64(0)
	files := make(map[string]string)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := f.Name
		junk := false
		for _, s := range strings.Split(name, "/") {
			if strings.HasPrefix(s, ".") || s == "__MACOSX" {
				junk = true
			}
		}
		if junk {
			continue // already validated in the first pass
		}
		if root != "" {
			name = strings.TrimPrefix(name, root+"/")
			if name == "" {
				continue
			}
		}
		if strings.Contains(name, "/") {
			return nil, fmt.Errorf("unexpected subdirectory in zip: %q (only a single root folder is allowed)", name)
		}
		if !editorFilenameRegex.MatchString(name) {
			return nil, fmt.Errorf("unsafe file name in zip: %q", name)
		}
		total += int64(f.UncompressedSize64)
		if total > editorMaxZipSize {
			return nil, fmt.Errorf("zip too large (uncompressed > %d bytes)", editorMaxZipSize)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(rc, editorMaxZipSize+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(content)) > editorMaxZipSize {
			return nil, fmt.Errorf("zip entry too large: %q", name)
		}
		// The size check above must not trust the declared UncompressedSize64
		// header (it can understate the real size); count the actual bytes read.
		total -= int64(f.UncompressedSize64)
		total += int64(len(content))
		if total > editorMaxZipSize {
			return nil, fmt.Errorf("zip too large (uncompressed > %d bytes)", editorMaxZipSize)
		}
		files[name] = string(content)
	}
	if _, ok := files["questionnaire.json"]; !ok {
		return nil, fmt.Errorf("questionnaire.json missing at zip root")
	}
	return files, nil
}

// editorDownloadHandle sends a committed survey as zip (requires editor password;
// the bundle contains the results password hash).
func editorDownloadHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	username, ok := editorRequireAuth(rw, r)
	if !ok {
		return
	}
	id := r.PostFormValue("id")
	if !editorFilenameRegex.MatchString(id) {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "invalid id"})
		return
	}
	if !editorVisible(username, id) {
		editorWriteJSON(rw, http.StatusForbidden, editorJSONResponse{OK: false, Error: "forbidden"})
		return
	}
	bundle, err := readBundleFromDir(filepath.Join(config.DataFolder, id))
	if err != nil {
		editorWriteJSON(rw, http.StatusNotFound, editorJSONResponse{OK: false, Error: "not found"})
		return
	}
	buf := bytes.NewBuffer(nil)
	zw := zip.NewWriter(buf)
	names := make([]string, 0, len(bundle.Files))
	for name := range bundle.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
			return
		}
		w.Write([]byte(bundle.Files[name]))
	}
	if err := zw.Close(); err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}
	rw.Header().Set("Content-Type", "application/zip")
	rw.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.zip\"", id))
	rw.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	rw.Write(buf.Bytes())
}

// editorCommitHandle commits a new survey: verify auth, write to temp dir, validate with
// the production loader, atomically move into place, lock down permissions, reload.
func editorCommitHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if config.editorDisabled {
		editorDisabledResponse(rw)
		return
	}
	r.Body = http.MaxBytesReader(rw, r.Body, editorMaxBodySize)
	var req editorCommitRequest
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "bad request: " + err.Error()})
		return
	}
	username, ok := verifyEditorPassword(req.User, req.Password)
	if !ok {
		if config.LogFailedLogin {
			log.Printf("Failed editor login from %s", helper.GetRealIP(r))
		}
		editorWriteJSON(rw, http.StatusForbidden, editorJSONResponse{OK: false, Error: "forbidden"})
		return
	}
	slug := strings.TrimSpace(req.Slug)
	if !editorSlugRegex.MatchString(slug) {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "invalid slug (lowercase [a-z0-9-], start with letter/digit, max 64 chars)"})
		return
	}
	if len(req.Files) == 0 {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "no files"})
		return
	}

	// Find a free key: random 6-char uppercase prefix + user slug
	var key, tmpDir string
	for attempt := 0; attempt < 10; attempt++ {
		prefix := make([]byte, 6)
		for i := range prefix {
			prefix[i] = editorPrefixChars[rand.Intn(len(editorPrefixChars))]
		}
		key = string(prefix) + "-" + slug
		questionnairesLock.RLock()
		_, loaded := questionnaires[key]
		questionnairesLock.RUnlock()
		if loaded {
			continue
		}
		if _, err := os.Stat(filepath.Join(config.DataFolder, key)); err == nil {
			continue
		}
		tmpDir, err = os.MkdirTemp(config.DataFolder, ".tmp-commit-")
		if err != nil {
			editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
			return
		}
		break
	}
	if tmpDir == "" {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "can not generate free key"})
		return
	}
	// We only keep tmpDir on success; clean up otherwise
	success := false
	defer func() {
		if !success {
			os.RemoveAll(tmpDir)
		}
	}()

	if err := validateBundle(req.Files, key); err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{err.Error()}})
		return
	}
	if err := writeBundleToDir(tmpDir, req.Files); err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{err.Error()}})
		return
	}
	if username != "" {
		if err := os.WriteFile(filepath.Join(tmpDir, ".owner"), []byte(username+"\n"), 0644); err != nil {
			editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
			return
		}
	}

	finalDir := filepath.Join(config.DataFolder, key)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}
	success = true

	// Lock down: dir read-only, files read-only except questionnaire.json (setmeta needs it writable)
	entries, err := os.ReadDir(finalDir)
	if err == nil {
		for i := range entries {
			mode := os.FileMode(0444)
			if entries[i].Name() == "questionnaire.json" {
				mode = 0644
			}
			os.Chmod(filepath.Join(finalDir, entries[i].Name()), mode)
		}
	}
	os.Chmod(finalDir, 0555)

	if err := reloadQuestionnaires(); err != nil {
		log.Printf("editor: commit of %s succeeded but reload failed: %s", key, err.Error())
	}
	log.Printf("editor: committed questionnaire %s (owner %q) from %s", key, username, helper.GetRealIP(r))
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{
		OK:  true,
		Key: key,
		URL: config.ServerPath + "/" + key,
	})
}

// editorSetmetaHandle changes whitelisted metadata fields of a committed survey.
// The resulting questionnaire.json is validated with the production loader before writing.
func editorSetmetaHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	username, ok := editorRequireAuth(rw, r)
	if !ok {
		return
	}
	editorDirLock.Lock()
	defer editorDirLock.Unlock()
	id := r.PostFormValue("id")
	if !editorFilenameRegex.MatchString(id) {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "invalid id"})
		return
	}
	if !editorVisible(username, id) {
		editorWriteJSON(rw, http.StatusForbidden, editorJSONResponse{OK: false, Error: "forbidden"})
		return
	}

	dir := filepath.Join(config.DataFolder, id)
	b, err := os.ReadFile(filepath.Join(dir, "questionnaire.json"))
	if err != nil {
		editorWriteJSON(rw, http.StatusNotFound, editorJSONResponse{OK: false, Error: "not found"})
		return
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(b, &doc); err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "can not parse questionnaire.json"})
		return
	}

	changed := false
	if v := r.PostFormValue("open"); v != "" {
		if !editorSetmetaWhitelist["Open"] {
			editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "field not allowed"})
			return
		}
		if v != "true" && v != "false" {
			editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "open must be exactly 'true' or 'false'"})
			return
		}
		doc["Open"] = v == "true"
		changed = true
	}
	for _, field := range []string{"Password", "PasswordMethod", "Contact"} {
		v := r.PostFormValue(field)
		if v == "" {
			continue
		}
		if !editorSetmetaWhitelist[field] {
			editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "field not allowed"})
			return
		}
		doc[field] = v
		changed = true
	}
	if !changed {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "no whitelisted field given"})
		return
	}
	if pm, ok := doc["PasswordMethod"].(string); ok && !registry.PasswordMethodExists(pm) {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{fmt.Sprintf("unknown password method '%s'", pm)}})
		return
	}

	newJSON, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}

	// Validate the full resulting questionnaire in memory before touching the real file
	bundle, err := readBundleFromDir(dir)
	if err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}
	bundle.Files["questionnaire.json"] = string(newJSON)
	if err := validateBundle(bundle.Files, id); err != nil {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{err.Error()}})
		return
	}

	if err := writeQuestionnaireJSONAtomic(dir, newJSON); err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}
	if err := reloadQuestionnaires(); err != nil {
		log.Printf("editor: setmeta on %s succeeded but reload failed: %s", id, err.Error())
	}
	log.Printf("editor: metadata updated for %s (owner %q) from %s", id, username, helper.GetRealIP(r))
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{OK: true})
}

// editorDeleteHandle permanently deletes a committed survey:
//  1. the survey is closed (Open=false + reload) so no new answers come in,
//  2. all current answers are deleted via the datasafe,
//  3. the survey directory is replaced by a tombstone (.deleted marker), so the
//     key stays reserved and no new survey can overwrite the old link.
//
// The request must carry confirm == id, otherwise nothing is deleted.
func editorDeleteHandle(rw http.ResponseWriter, r *http.Request) {
	if !editorRateAllow(r) {
		editorRateLimited(rw)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		rw.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	username, ok := editorRequireAuth(rw, r)
	if !ok {
		return
	}
	editorDirLock.Lock()
	defer editorDirLock.Unlock()
	id := r.PostFormValue("id")
	if !editorFilenameRegex.MatchString(id) {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "invalid id"})
		return
	}
	if r.PostFormValue("confirm") != id {
		editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Error: "confirmation does not match id"})
		return
	}
	if !editorVisible(username, id) {
		editorWriteJSON(rw, http.StatusForbidden, editorJSONResponse{OK: false, Error: "forbidden"})
		return
	}

	questionnairesLock.RLock()
	q, ok := questionnaires[id]
	_, deleted := deletedQuestionnaires[id]
	questionnairesLock.RUnlock()
	if !ok {
		if deleted {
			editorWriteJSON(rw, http.StatusGone, editorJSONResponse{OK: false, Error: "already deleted"})
			return
		}
		editorWriteJSON(rw, http.StatusNotFound, editorJSONResponse{OK: false, Error: "not found"})
		return
	}

	dir := filepath.Join(config.DataFolder, id)

	// 1. Close the survey so no new answers come in
	if q.Open {
		b, err := os.ReadFile(filepath.Join(dir, "questionnaire.json"))
		if err != nil {
			editorWriteJSON(rw, http.StatusNotFound, editorJSONResponse{OK: false, Error: "not found"})
			return
		}
		var doc map[string]interface{}
		if err := json.Unmarshal(b, &doc); err != nil {
			editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "can not parse questionnaire.json"})
			return
		}
		doc["Open"] = false
		newJSON, err := json.MarshalIndent(doc, "", "    ")
		if err != nil {
			editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
			return
		}
		bundle, err := readBundleFromDir(dir)
		if err != nil {
			editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
			return
		}
		bundle.Files["questionnaire.json"] = string(newJSON)
		if err := validateBundle(bundle.Files, id); err != nil {
			editorWriteJSON(rw, http.StatusBadRequest, editorJSONResponse{OK: false, Errors: []string{err.Error()}})
			return
		}
		if err := writeQuestionnaireJSONAtomic(dir, newJSON); err != nil {
			editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
			return
		}
		if err := reloadQuestionnaires(); err != nil {
			log.Printf("editor: close-before-delete of %s succeeded but reload failed: %s", id, err.Error())
		}
	}

	// 2. Delete all current answers. The close+reload above already made new
	// submissions fail the Open check; taking answersLock's write lock here
	// additionally waits for submissions that were in flight when the survey was
	// closed, so no answer can be written after the deletion.
	safe, ok := registry.GetDataSafe(config.DataSafe)
	if !ok {
		log.Printf("editor: can not get datasafe %s", config.DataSafe)
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}
	answersLock.Lock()
	delErr := safe.DeleteData(id)
	answersLock.Unlock()
	if delErr != nil {
		log.Printf("editor: error deleting answers for questionnaire %s: %s", id, delErr.Error())
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}

	// 3. Replace the survey directory by a tombstone, reserving the key
	marker, err := json.Marshal(deletedMarker{Language: q.Language, DeletedAt: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}
	if err := tombstoneDir(dir, marker); err != nil {
		log.Printf("editor: error tombstoning questionnaire %s: %s", id, err.Error())
		editorWriteJSON(rw, http.StatusInternalServerError, editorJSONResponse{OK: false, Error: "internal error"})
		return
	}

	if err := reloadQuestionnaires(); err != nil {
		log.Printf("editor: delete of %s succeeded but reload failed: %s", id, err.Error())
	}
	log.Printf("editor: deleted questionnaire %s (owner %q) from %s", id, username, helper.GetRealIP(r))
	editorWriteJSON(rw, http.StatusOK, editorJSONResponse{OK: true})
}

// tombstoneDir empties a committed survey directory and writes the .deleted marker.
// The directory itself is kept (key reservation); permissions are restored to 0555.
func tombstoneDir(dir string, marker []byte) error {
	if err := os.Chmod(dir, 0755); err != nil {
		return err
	}
	defer os.Chmod(dir, 0555)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for i := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entries[i].Name())); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, ".deleted"), marker, 0444)
}

// writeQuestionnaireJSONAtomic replaces questionnaire.json in dir via a
// temporary file and rename, so a crash can not leave a half-written file.
// The committed directory is 0555; it is made writable for the rename and
// restored afterwards.
func writeQuestionnaireJSONAtomic(dir string, content []byte) error {
	tmp := filepath.Join(dir, ".questionnaire.json.tmp")
	final := filepath.Join(dir, "questionnaire.json")
	if err := os.Chmod(dir, 0755); err != nil {
		return err
	}
	defer os.Chmod(dir, 0555)
	if err := os.WriteFile(tmp, content, 0644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Chmod(final, 0644)
}

// copyDir recursively copies a directory (used to validate setmeta changes on a copy).
func copyDir(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}
	for i := range entries {
		s := filepath.Join(src, entries[i].Name())
		d := filepath.Join(dst, entries[i].Name())
		if entries[i].IsDir() {
			if err := copyDir(s, d); err != nil {
				return err
			}
			continue
		}
		content, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		if err := os.WriteFile(d, content, 0644); err != nil {
			return err
		}
	}
	return nil
}
