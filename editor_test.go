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
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	_ "github.com/Top-Ranger/questiongo/datasafe"
	_ "github.com/Top-Ranger/questiongo/format"
	_ "github.com/Top-Ranger/questiongo/passwordmethods"
	_ "github.com/Top-Ranger/questiongo/question"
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

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

var _ = io.Discard
