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
	"encoding/binary"
	"encoding/json"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	_ "github.com/Top-Ranger/questiongo/datasafe"
	_ "github.com/Top-Ranger/questiongo/format"
	_ "github.com/Top-Ranger/questiongo/passwordmethods"
	_ "github.com/Top-Ranger/questiongo/question"
	"github.com/Top-Ranger/questiongo/registry"
	"github.com/Top-Ranger/questiongo/translation"
)

func setupEditorTest(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		// committed surveys are read-only by design; restore writability for TempDir cleanup
		filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err == nil {
				os.Chmod(p, info.Mode().Perm()|0222)
			}
			return nil
		})
	})
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0755); err != nil {
		t.Fatal(err)
	}
	// pre-existing ownerless survey (copy whole directory)
	if err := copyDir("data/test", filepath.Join(dir, "data", "test")); err != nil {
		t.Fatal(err)
	}

	config = Config{
		Language:              "en",
		DataFolder:            filepath.Join(dir, "data"),
		DataSafe:              "fileappend",
		DataSafeConfig:        filepath.Join(dir, "datasafe"),
		ServerPath:            "",
		EditorPasswordsMethod: "plain",
		EditorPasswords:       []string{"alice:editor", "bob:editor"}, // same password on purpose: users must still be distinguished
		EditorAdmin:           "alice",
		LogFailedLogin:        true,
	}
	if err := translation.SetDefaultTranslation("en"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.DataSafeConfig, []byte(filepath.Join(dir, "results")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := reloadQuestionnaires(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func goodBundle() map[string]string {
	return map[string]string{
		"questionnaire.json": `{
    "Password": "res", "PasswordMethod": "plain", "Open": true, "Language": "en",
    "Start": "start.txt", "StartFormat": "plain", "End": "end.txt", "EndFormat": "plain",
    "Contact": "test@example.org", "RandomOrderPages": false,
    "DoNotRandomiseFirstNPages": 0, "DoNotRandomiseLastNPages": 0,
    "ShowProgress": true, "AllowBack": true,
    "Pages": [{"RandomOrderQuestions": false, "Questions": [["sc1", "single choice", "sc1.json"]]}]
}`,
		"start.txt": "hello",
		"end.txt":   "bye",
		"sc1.json":  `{"Random": false, "Required": true, "Format": "plain", "Question": "Pick one", "Answers": [["a", "A"], ["b", "B"]]}`,
	}
}

func postJSON(t *testing.T, handler http.HandlerFunc, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func postForm(t *testing.T, handler http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func decodeResp(t *testing.T, w *httptest.ResponseRecorder) editorJSONResponse {
	t.Helper()
	var resp editorJSONResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("can not decode response %q: %s", w.Body.String(), err)
	}
	return resp
}

func TestEditorFlow(t *testing.T) {
	dir := setupEditorTest(t)

	// editor page renders
	w := httptest.NewRecorder()
	editorHandle(w, httptest.NewRequest(http.MethodGet, "/editor.html", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "flex-item") {
		t.Fatalf("editor.html did not render: %d", w.Code)
	}

	// questiontypes endpoint
	w = httptest.NewRecorder()
	editorQuestionTypesHandle(w, httptest.NewRequest(http.MethodGet, "/", nil))
	resp := decodeResp(t, w)
	if !resp.OK || resp.Types == nil {
		t.Fatalf("questiontypes failed: %+v", resp)
	}

	// validate: bad bundle
	bad := goodBundle()
	bad["questionnaire.json"] = strings.Replace(bad["questionnaire.json"], `"single choice"`, `"no such type"`, 1)
	w = postJSON(t, editorValidateHandle, editorCommitRequest{Files: bad})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad bundle, got %d", w.Code)
	}

	// validate: good bundle
	w = postJSON(t, editorValidateHandle, editorCommitRequest{Files: goodBundle()})
	if resp := decodeResp(t, w); !resp.OK {
		t.Fatalf("good bundle should validate: %+v", resp)
	}

	// commit: wrong password
	w = postJSON(t, editorCommitHandle, editorCommitRequest{User: "alice", Password: "wrong", Slug: "mysurvey", Files: goodBundle()})
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong pw, got %d", w.Code)
	}

	// commit: unknown user
	w = postJSON(t, editorCommitHandle, editorCommitRequest{User: "mallory", Password: "editor", Slug: "mysurvey", Files: goodBundle()})
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unknown user, got %d", w.Code)
	}

	// commit: bad slug
	w = postJSON(t, editorCommitHandle, editorCommitRequest{User: "alice", Password: "editor", Slug: "Bad Slug!", Files: goodBundle()})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad slug, got %d", w.Code)
	}

	// commit: correct - as alice
	w = postJSON(t, editorCommitHandle, editorCommitRequest{User: "alice", Password: "editor", Slug: "mysurvey", Files: goodBundle()})
	resp = decodeResp(t, w)
	if !resp.OK || resp.Key == "" {
		t.Fatalf("commit failed: %+v", resp)
	}
	key := resp.Key

	// files on disk: dir 0555, questionnaire.json 0644, others 0444, .owner = alice
	fi, err := os.Stat(filepath.Join(dir, "data", key))
	if err != nil || fi.Mode().Perm() != 0555 {
		t.Fatalf("dir mode wrong: %v %v", fi.Mode(), err)
	}
	fi, _ = os.Stat(filepath.Join(dir, "data", key, "questionnaire.json"))
	if fi.Mode().Perm() != 0644 {
		t.Fatalf("questionnaire.json should be 0644, is %v", fi.Mode().Perm())
	}
	fi, _ = os.Stat(filepath.Join(dir, "data", key, "sc1.json"))
	if fi.Mode().Perm() != 0444 {
		t.Fatalf("sc1.json should be 0444, is %v", fi.Mode().Perm())
	}
	owner, _ := os.ReadFile(filepath.Join(dir, "data", key, ".owner"))
	if strings.TrimSpace(string(owner)) != "alice" {
		t.Fatalf("owner should be alice, is %q", owner)
	}

	// commit as bob with the SAME password: must be identified as bob, not alice
	w = postJSON(t, editorCommitHandle, editorCommitRequest{User: "bob", Password: "editor", Slug: "bobsurvey", Files: goodBundle()})
	resp = decodeResp(t, w)
	if !resp.OK {
		t.Fatalf("bob commit failed: %+v", resp)
	}
	bobKey := resp.Key
	bobOwner, _ := os.ReadFile(filepath.Join(dir, "data", bobKey, ".owner"))
	if strings.TrimSpace(string(bobOwner)) != "bob" {
		t.Fatalf("bob's survey must have owner bob, got %q", bobOwner)
	}

	// committed list: alice sees own key + ownerless test (admin), bob sees only his (none)
	w = postForm(t, editorCommittedHandle, url.Values{"user": {"alice"}, "pw": {"editor"}})
	resp = decodeResp(t, w)
	if !contains(resp.Keys, key) || !contains(resp.Keys, bobKey) || !contains(resp.Keys, "test") {
		t.Fatalf("alice (admin) should see %s, %s and test, got %v", key, bobKey, resp.Keys)
	}
	w = postForm(t, editorCommittedHandle, url.Values{"user": {"bob"}, "pw": {"editor"}})
	resp = decodeResp(t, w)
	if contains(resp.Keys, key) || contains(resp.Keys, "test") || !contains(resp.Keys, bobKey) {
		t.Fatalf("bob must see only his own survey %s, got %v", bobKey, resp.Keys)
	}

	// load: bob forbidden for alice's survey
	w = postForm(t, editorLoadHandle, url.Values{"user": {"bob"}, "pw": {"editor"}, "id": {key}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bob loading alice's survey, got %d", w.Code)
	}
	w = postForm(t, editorLoadHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}})
	if resp := decodeResp(t, w); !resp.OK || resp.Bundle == nil || len(resp.Bundle.Files) != 4 {
		t.Fatalf("load failed: %+v", resp)
	}

	// setmeta: change Open and Password
	w = postForm(t, editorSetmetaHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}, "open": {"false"}, "Password": {"newres"}})
	if resp := decodeResp(t, w); !resp.OK {
		t.Fatalf("setmeta failed: %+v", resp)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "data", key, "questionnaire.json"))
	var doc map[string]interface{}
	json.Unmarshal(b, &doc)
	if doc["Open"] != false || doc["Password"] != "newres" {
		t.Fatalf("setmeta not applied: %v", doc)
	}
	if doc["Language"] != "en" {
		t.Fatalf("language must be untouched: %v", doc["Language"])
	}

	// setmeta: unknown password method rejected, file unmodified
	w = postForm(t, editorSetmetaHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}, "PasswordMethod": {"nope"}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown password method, got %d", w.Code)
	}
	b2, _ := os.ReadFile(filepath.Join(dir, "data", key, "questionnaire.json"))
	if string(b) != string(b2) {
		t.Fatal("file must be unmodified after failed setmeta")
	}

	// setmeta: arbitrary open strings rejected, file unmodified
	w = postForm(t, editorSetmetaHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}, "open": {"yes"}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for open=yes, got %d", w.Code)
	}
	b3, _ := os.ReadFile(filepath.Join(dir, "data", key, "questionnaire.json"))
	if string(b2) != string(b3) {
		t.Fatal("file must be unmodified after rejected open value")
	}

	// setmeta: bob forbidden
	w = postForm(t, editorSetmetaHandle, url.Values{"user": {"bob"}, "pw": {"editor"}, "id": {key}, "open": {"true"}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bob setmeta, got %d", w.Code)
	}

	// download as zip, then upload roundtrip
	w = postForm(t, editorDownloadHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}})
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("download failed: %d", w.Code)
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("download is not a zip: %s", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["questionnaire.json"] || names[".owner"] {
		t.Fatalf("zip contents wrong: %v", names)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("zip", key+".zip")
	fw.Write(w.Body.Bytes())
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	wr := httptest.NewRecorder()
	editorUploadHandle(wr, r)
	if resp := decodeResp(t, wr); !resp.OK || resp.Bundle == nil {
		t.Fatalf("upload roundtrip failed: %+v", resp)
	}

	// upload: single root folder (as when users zip a whole directory), with .owner inside
	folderZip := new(bytes.Buffer)
	zwf := zip.NewWriter(folderZip)
	for name, content := range goodBundle() {
		f, _ := zwf.Create("SOMEROOT/" + name)
		f.Write([]byte(content))
	}
	fo, _ := zwf.Create("SOMEROOT/.owner")
	fo.Write([]byte("alice\n"))
	zwf.Close()
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("zip", "folder.zip")
	fw.Write(folderZip.Bytes())
	mw.Close()
	r = httptest.NewRequest(http.MethodPost, "/", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	wr = httptest.NewRecorder()
	editorUploadHandle(wr, r)
	resp = decodeResp(t, wr)
	if !resp.OK || resp.Bundle == nil {
		t.Fatalf("single-root-folder zip should upload: %+v", resp)
	}
	if _, ok := resp.Bundle.Files[".owner"]; ok {
		t.Fatal(".owner must not be imported from zip")
	}
	if _, ok := resp.Bundle.Files["questionnaire.json"]; !ok {
		t.Fatal("questionnaire.json must be at bundle root after stripping the folder")
	}

	// upload: exact user scenario - dir entry + folder with .owner, files, start/end
	userZip := new(bytes.Buffer)
	zwu := zip.NewWriter(userZip)
	zwu.Create("7A8IOS-fsf/")
	for name, content := range goodBundle() {
		f, _ := zwu.Create("7A8IOS-fsf/" + name)
		f.Write([]byte(content))
	}
	fo2, _ := zwu.Create("7A8IOS-fsf/.owner")
	fo2.Write([]byte("alice\n"))
	zwu.Close()
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("zip", "user.zip")
	fw.Write(userZip.Bytes())
	mw.Close()
	r = httptest.NewRequest(http.MethodPost, "/", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	wr = httptest.NewRecorder()
	editorUploadHandle(wr, r)
	if resp := decodeResp(t, wr); !resp.OK || resp.Bundle == nil || len(resp.Bundle.Files) != 4 {
		t.Fatalf("user-style zip should upload with 4 clean files: %+v", resp)
	}

	// upload: zip with macOS junk (.DS_Store at root, __MACOSX/) plus root folder
	macZip := new(bytes.Buffer)
	zwm := zip.NewWriter(macZip)
	fd0, _ := zwm.Create(".DS_Store")
	fd0.Write([]byte("junk"))
	fj, _ := zwm.Create("__MACOSX/._questionnaire.json")
	fj.Write([]byte("junk"))
	for name, content := range goodBundle() {
		f, _ := zwm.Create("MYROOT/" + name)
		f.Write([]byte(content))
	}
	zwm.Close()
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("zip", "mac.zip")
	fw.Write(macZip.Bytes())
	mw.Close()
	r = httptest.NewRequest(http.MethodPost, "/", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	wr = httptest.NewRecorder()
	editorUploadHandle(wr, r)
	if resp := decodeResp(t, wr); !resp.OK || resp.Bundle == nil || len(resp.Bundle.Files) != 4 {
		t.Fatalf("macOS-junk zip should upload with 4 clean files: %+v", resp)
	}

	// upload: .owner present but ignoreowner=false -> rejected
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("zip", "folder.zip")
	fw.Write(folderZip.Bytes())
	mw.WriteField("ignoreowner", "false")
	mw.Close()
	r = httptest.NewRequest(http.MethodPost, "/", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	wr = httptest.NewRecorder()
	editorUploadHandle(wr, r)
	if wr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for .owner with ignoreowner=false, got %d", wr.Code)
	}

	// upload: zip-slip attempt
	evil := new(bytes.Buffer)
	zw := zip.NewWriter(evil)
	f, _ := zw.Create("../evil.txt")
	f.Write([]byte("x"))
	zw.Close()
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("zip", "evil.zip")
	fw.Write(evil.Bytes())
	mw.Close()
	r = httptest.NewRequest(http.MethodPost, "/", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	wr = httptest.NewRecorder()
	editorUploadHandle(wr, r)
	if wr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for zip-slip, got %d", wr.Code)
	}

	// survey is served
	questionnairesLock.RLock()
	_, ok := questionnaires[key]
	questionnairesLock.RUnlock()
	if !ok {
		t.Fatal("committed survey not loaded")
	}
}

func TestLoadQuestionnaireFromFS(t *testing.T) {
	setupEditorTest(t)
	files := goodBundle()

	// in-memory fs.FS
	mfs := fstest.MapFS{}
	for name, content := range files {
		mfs[name] = &fstest.MapFile{Data: []byte(content)}
	}
	if _, err := LoadQuestionnaire(mfs, ".", "questionnaire.json", "memfs"); err != nil {
		t.Fatalf("LoadQuestionnaire on fstest.MapFS failed: %s", err)
	}

	// zip.Reader as fs.FS (single root folder, stripped with fs.Sub)
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)
	for name, content := range files {
		f, _ := zw.Create("ROOT/" + name)
		f.Write([]byte(content))
	}
	zw.Close()
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	sub, err := fs.Sub(zr, "ROOT")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadQuestionnaire(sub, ".", "questionnaire.json", "zipfs"); err != nil {
		t.Fatalf("LoadQuestionnaire on zip fs.Sub failed: %s", err)
	}

	// LoadAllQuestionnaires on an in-memory fs with one survey folder
	all := fstest.MapFS{}
	for name, content := range files {
		all["data/mysurvey/"+name] = &fstest.MapFile{Data: []byte(content)}
	}
	qs, err := LoadAllQuestionnaires(all, "data")
	if err != nil {
		t.Fatalf("LoadAllQuestionnaires on MapFS failed: %s", err)
	}
	if _, ok := qs["mysurvey"]; !ok {
		t.Fatalf("expected mysurvey in %v", qs)
	}
}

func TestEditorDelete(t *testing.T) {
	dir := setupEditorTest(t)

	// use the synchronous filesafe so answer deletion is deterministic in the test
	safe, ok := registry.GetDataSafe("filesafe")
	if !ok {
		t.Fatal("filesafe not registered")
	}
	if err := safe.LoadConfig([]byte(filepath.Join(dir, "results"))); err != nil {
		t.Fatal(err)
	}
	config.DataSafe = "filesafe"

	// commit two surveys as alice: one English, one German
	w := postJSON(t, editorCommitHandle, editorCommitRequest{User: "alice", Password: "editor", Slug: "deleteme", Files: goodBundle()})
	resp := decodeResp(t, w)
	if !resp.OK {
		t.Fatalf("commit failed: %+v", resp)
	}
	key := resp.Key

	deBundle := goodBundle()
	deBundle["questionnaire.json"] = strings.Replace(deBundle["questionnaire.json"], `"Language": "en"`, `"Language": "de"`, 1)
	w = postJSON(t, editorCommitHandle, editorCommitRequest{User: "alice", Password: "editor", Slug: "loeschen", Files: deBundle})
	resp = decodeResp(t, w)
	if !resp.OK {
		t.Fatalf("commit failed: %+v", resp)
	}
	deKey := resp.Key

	// store an answer for the English survey
	if err := safe.SaveData(key, []string{"sc1"}, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	data, err := safe.GetData(key, []string{"sc1"})
	if err != nil || len(data) != 1 || len(data[0]) != 1 {
		t.Fatalf("expected one stored answer, got %v (%v)", data, err)
	}

	// delete without auth -> 403
	w = postForm(t, editorDeleteHandle, url.Values{"id": {key}, "confirm": {key}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without auth, got %d", w.Code)
	}

	// delete with missing/wrong confirm -> 400, survey untouched
	w = postForm(t, editorDeleteHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing confirm, got %d", w.Code)
	}
	w = postForm(t, editorDeleteHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}, "confirm": {"wrong"}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for wrong confirm, got %d", w.Code)
	}
	questionnairesLock.RLock()
	_, stillThere := questionnaires[key]
	questionnairesLock.RUnlock()
	if !stillThere {
		t.Fatal("survey must still exist after failed delete attempts")
	}

	// delete by non-owner non-admin -> 403
	w = postForm(t, editorDeleteHandle, url.Values{"user": {"bob"}, "pw": {"editor"}, "id": {key}, "confirm": {key}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bob, got %d", w.Code)
	}

	// delete unknown id -> 404
	w = postForm(t, editorDeleteHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {"ZZZZZZ-nope"}, "confirm": {"ZZZZZZ-nope"}})
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown id, got %d", w.Code)
	}

	// real delete as owner
	w = postForm(t, editorDeleteHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}, "confirm": {key}})
	if resp := decodeResp(t, w); !resp.OK {
		t.Fatalf("delete failed: %d %+v", w.Code, resp)
	}

	// in-memory state: gone from questionnaires, present in tombstones (language kept)
	questionnairesLock.RLock()
	_, ok = questionnaires[key]
	tomb, isDeleted := deletedQuestionnaires[key]
	questionnairesLock.RUnlock()
	if ok {
		t.Fatal("deleted survey must not be in questionnaires map")
	}
	if !isDeleted || tomb.Language != "en" {
		t.Fatalf("tombstone missing or wrong: %v", tomb)
	}

	// on disk: directory kept (key reserved), only .deleted left
	surveyDir := filepath.Join(dir, "data", key)
	fi, err := os.Stat(surveyDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("tombstone dir must exist to reserve the key: %v", err)
	}
	entries, err := os.ReadDir(surveyDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != ".deleted" {
		t.Fatalf("tombstone dir must contain only .deleted, got %v (%v)", entries, err)
	}
	marker, _ := os.ReadFile(filepath.Join(surveyDir, ".deleted"))
	var m deletedMarker
	if err := json.Unmarshal(marker, &m); err != nil || m.Language != "en" || m.DeletedAt == "" {
		t.Fatalf("bad tombstone marker: %s (%v)", marker, err)
	}

	// answers are gone
	data, err = safe.GetData(key, []string{"sc1"})
	if err != nil || len(data) != 1 || len(data[0]) != 0 {
		t.Fatalf("answers must be deleted, got %v (%v)", data, err)
	}

	// old link shows the localized deleted message with 404
	w = httptest.NewRecorder()
	questionnaireHandle(w, httptest.NewRequest(http.MethodGet, "/"+key, nil))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "deleted") {
		t.Fatalf("old link must show deleted message with 404, got %d: %.200s", w.Code, w.Body.String())
	}

	// answering on the deleted survey is rejected
	w = postForm(t, answerHandle, url.Values{"id": {key}})
	if w.Code != http.StatusNotFound {
		t.Fatalf("answer on deleted survey must be 404, got %d", w.Code)
	}

	// deleting again -> 410
	w = postForm(t, editorDeleteHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}, "confirm": {key}})
	if w.Code != http.StatusGone {
		t.Fatalf("expected 410 for repeated delete, got %d", w.Code)
	}

	// the slug itself is reusable (random prefix reserves only the exact key)
	w = postJSON(t, editorCommitHandle, editorCommitRequest{User: "alice", Password: "editor", Slug: "deleteme", Files: goodBundle()})
	if resp := decodeResp(t, w); !resp.OK || resp.Key == key {
		t.Fatalf("reusing the slug must work with a fresh key, got %+v", resp)
	}

	// German survey: deleted page in German
	w = postForm(t, editorDeleteHandle, url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {deKey}, "confirm": {deKey}})
	if resp := decodeResp(t, w); !resp.OK {
		t.Fatalf("delete of de survey failed: %+v", resp)
	}
	w = httptest.NewRecorder()
	questionnaireHandle(w, httptest.NewRequest(http.MethodGet, "/"+deKey, nil))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "gelöscht") {
		t.Fatalf("old link must show German deleted message, got %d: %.200s", w.Code, w.Body.String())
	}

	// reload rebuilds the tombstone map from disk
	if err := reloadQuestionnaires(); err != nil {
		t.Fatal(err)
	}
	questionnairesLock.RLock()
	_, isDeleted = deletedQuestionnaires[key]
	_, isDeletedDe := deletedQuestionnaires[deKey]
	questionnairesLock.RUnlock()
	if !isDeleted || !isDeletedDe {
		t.Fatal("tombstones must survive reload")
	}
}

func TestEditorDeleteWaitsForInFlightAnswers(t *testing.T) {
	dir := setupEditorTest(t)

	safe, ok := registry.GetDataSafe("filesafe")
	if !ok {
		t.Fatal("filesafe not registered")
	}
	if err := safe.LoadConfig([]byte(filepath.Join(dir, "results"))); err != nil {
		t.Fatal(err)
	}
	config.DataSafe = "filesafe"

	w := postJSON(t, editorCommitHandle, editorCommitRequest{User: "alice", Password: "editor", Slug: "race", Files: goodBundle()})
	resp := decodeResp(t, w)
	if !resp.OK {
		t.Fatalf("commit failed: %+v", resp)
	}
	key := resp.Key

	// Simulate an answer submission in flight: answerHandle holds answersLock's
	// read lock from the Open check until SaveData returns. The delete must
	// block until that lock is released.
	answersLock.RLock()
	done := make(chan int, 1)
	go func() {
		form := url.Values{"user": {"alice"}, "pw": {"editor"}, "id": {key}, "confirm": {key}}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		editorDeleteHandle(w, r)
		done <- w.Code
	}()
	select {
	case code := <-done:
		answersLock.RUnlock()
		t.Fatalf("delete must wait for in-flight answers, but returned %d", code)
	case <-time.After(200 * time.Millisecond):
	}
	answersLock.RUnlock()
	if code := <-done; code != http.StatusOK {
		t.Fatalf("delete should succeed once the in-flight answer finished, got %d", code)
	}

	// the survey is tombstoned and its answers are gone
	questionnairesLock.RLock()
	_, stillThere := questionnaires[key]
	_, isDeleted := deletedQuestionnaires[key]
	questionnairesLock.RUnlock()
	if stillThere || !isDeleted {
		t.Fatal("survey must be tombstoned after delete")
	}
	data, err := safe.GetData(key, []string{"sc1"})
	if err != nil || len(data) != 1 || len(data[0]) != 0 {
		t.Fatalf("answers must be deleted, got %v (%v)", data, err)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

var _ = io.Discard

func TestExtractZipRejectsLyingSizeHeaders(t *testing.T) {
	setupEditorTest(t)

	// Build a zip on a seekable file so sizes are written into the local
	// headers (no data descriptors), then patch the uncompressed-size fields
	// in both local and central directory headers to understate the real
	// decompressed size. The total cap must use the actual bytes read.
	tmp, err := os.CreateTemp(t.TempDir(), "zip")
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	zw := zip.NewWriter(tmp)
	big := bytes.Repeat([]byte("A"), 15<<20) // 15 MiB each, under the per-entry cap
	for _, name := range []string{"questionnaire.json", "big1", "big2"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(big); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(tmp)
	if err != nil {
		t.Fatal(err)
	}

	// Patch uncompressed-size fields structurally: walk the central directory
	// via the EOCD record and patch both central entries and their local headers.
	eocd := bytes.LastIndex(data, []byte("PK\x05\x06"))
	if eocd < 0 {
		t.Fatal("EOCD not found")
	}
	entryCount := int(binary.LittleEndian.Uint16(data[eocd+10 : eocd+12]))
	cdOffset := int(binary.LittleEndian.Uint32(data[eocd+16 : eocd+20]))
	patch := func(offset int) {
		binary.LittleEndian.PutUint32(data[offset:offset+4], 1)
	}
	for i, off := 0, cdOffset; i < entryCount; i++ {
		if !bytes.HasPrefix(data[off:], []byte("PK\x01\x02")) {
			t.Fatalf("bad central entry at %d", off)
		}
		patch(off + 24) // central: uncompressed size
		localOff := int(binary.LittleEndian.Uint32(data[off+42 : off+46]))
		if !bytes.HasPrefix(data[localOff:], []byte("PK\x03\x04")) {
			t.Fatalf("bad local header at %d", localOff)
		}
		patch(localOff + 22) // local: uncompressed size
		off += 46 + int(binary.LittleEndian.Uint16(data[off+28:off+30])) + int(binary.LittleEndian.Uint16(data[off+30:off+32])) + int(binary.LittleEndian.Uint16(data[off+32:off+34]))
	}

	_, err = extractZip(data, true)
	if err == nil {
		t.Fatal("expected zip with understated size headers to be rejected")
	}
	if !strings.Contains(err.Error(), "zip too large") && !strings.Contains(err.Error(), "not a valid zip file") {
		t.Fatalf("expected total size or zip format error, got: %s", err)
	}
}

func TestExtractZipTotalSizeCap(t *testing.T) {
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)
	chunk := bytes.Repeat([]byte("B"), 1<<20)
	for i := 0; i < 30; i++ { // 30 MiB total, each entry well under the per-entry cap
		w, err := zw.Create("file" + strconv.Itoa(i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := extractZip(buf.Bytes(), true)
	if err == nil {
		t.Fatal("expected zip exceeding the total size cap to be rejected")
	}
	if !strings.Contains(err.Error(), "zip too large") {
		t.Fatalf("expected total size error, got: %s", err)
	}
}
