// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcus Soll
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

package datasafe

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Top-Ranger/questiongo/registry"
)

func init() {
	fs := &fileSafe{}
	err := registry.RegisterDataSafe(fs, "filesafe")
	if err != nil {
		log.Panicln(err)
	}
}

var ErrFileSafeNotConfigured = errors.New("filesafe: usage before configuration is used")

var ErrFileSafeInvalidID = errors.New("filesafe: id must not be empty, '.', '..' or contain path separators")

const fileSafeTmpPrefix = ".tmp-"

type fileSafeAnswer struct {
	Question string `json:"question"`
	Data     string `json:"data"`
}

type fileSafeRecord struct {
	Questionnaire string           `json:"questionnaire"`
	Time          time.Time        `json:"time"`
	Answers       []fileSafeAnswer `json:"answers"`
}

type fileSafe struct {
	mutex      sync.RWMutex
	path       string
	configured bool
	counters   map[string]uint64
}

func fileSafeValidID(id string) error {
	if id == "" || id == "." || id == ".." {
		return ErrFileSafeInvalidID
	}
	if strings.ContainsAny(id, "/\\\x00") {
		return ErrFileSafeInvalidID
	}
	return nil
}

func (fs *fileSafe) SaveData(questionnaireID string, questionID, data []string) error {
	if err := fileSafeValidID(questionnaireID); err != nil {
		return err
	}
	if len(questionID) != len(data) {
		return fmt.Errorf("filesafe: len(questionID)=%d does not match len(data)=%d", len(questionID), len(data))
	}

	fs.mutex.Lock()
	defer fs.mutex.Unlock()

	if !fs.configured {
		return ErrFileSafeNotConfigured
	}

	dir := filepath.Join(fs.path, questionnaireID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("filesafe: can not create %s: %w", dir, err)
	}

	seq, err := fs.nextSequence(questionnaireID, dir)
	if err != nil {
		return err
	}

	record := fileSafeRecord{
		Questionnaire: questionnaireID,
		Time:          time.Now(),
		Answers:       make([]fileSafeAnswer, len(questionID)),
	}
	for i := range questionID {
		record.Answers[i] = fileSafeAnswer{Question: questionID[i], Data: data[i]}
	}

	b, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("filesafe: can not marshal record: %w", err)
	}
	b = append(b, '\n')

	tmp, err := os.CreateTemp(dir, fileSafeTmpPrefix+"*.json")
	if err != nil {
		return fmt.Errorf("filesafe: can not create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	finalName := filepath.Join(dir, fmt.Sprintf("%020d-%d.json", seq, record.Time.UnixNano()))

	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("filesafe: can not write temp file %s: %w", tmpName, err)
	}

	if err := os.Rename(tmpName, finalName); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("filesafe: can not rename %s to %s: %w", tmpName, finalName, err)
	}

	fs.syncDir(dir)

	return nil
}

func (fs *fileSafe) nextSequence(questionnaireID, dir string) (uint64, error) {
	if seq, ok := fs.counters[questionnaireID]; ok {
		fs.counters[questionnaireID] = seq + 1
		return seq, nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("filesafe: can not read %s: %w", dir, err)
	}

	max := uint64(0)
	for _, e := range entries {
		name := e.Name()
		if len(name) < 22 || name[20] != '-' || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, fileSafeTmpPrefix) {
			continue
		}
		seq, err := strconv.ParseUint(name[:20], 10, 64)
		if err != nil {
			continue
		}
		if seq >= max {
			max = seq + 1
		}
	}
	if fs.counters == nil {
		fs.counters = make(map[string]uint64)
	}
	fs.counters[questionnaireID] = max + 1
	return max, nil
}

func (fs *fileSafe) syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		log.Printf("filesafe: can not open %s for fsync: %s", dir, err.Error())
		return
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		log.Printf("filesafe: can not fsync %s: %s", dir, err.Error())
	}
}

func (fs *fileSafe) LoadConfig(data []byte) error {
	p := strings.TrimSpace(string(data))
	if p == "" {
		return errors.New("filesafe: empty path in config")
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return fmt.Errorf("filesafe: can not create %s: %w", p, err)
	}
	fs.mutex.Lock()
	defer fs.mutex.Unlock()
	fs.path = p
	fs.configured = true
	fs.counters = make(map[string]uint64)
	return nil
}

func (fs *fileSafe) GetData(questionnaireID string, questionID []string) ([][]string, error) {
	if err := fileSafeValidID(questionnaireID); err != nil {
		return nil, err
	}

	fs.mutex.RLock()
	defer fs.mutex.RUnlock()

	if !fs.configured {
		return nil, ErrFileSafeNotConfigured
	}

	result := make([][]string, len(questionID))
	for i := range result {
		result[i] = []string{}
	}

	dir := filepath.Join(fs.path, questionnaireID)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return result, nil
	} else if err != nil {
		return nil, fmt.Errorf("filesafe: can not read %s: %w", dir, err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, fileSafeTmpPrefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	questionIndex := make(map[string][]int, len(questionID))
	for i := range questionID {
		questionIndex[questionID[i]] = append(questionIndex[questionID[i]], i)
	}

	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("filesafe: can not read %s: %w", filepath.Join(dir, name), err)
		}
		var record fileSafeRecord
		if err := json.Unmarshal(b, &record); err != nil {
			return nil, fmt.Errorf("filesafe: can not parse %s: %w", filepath.Join(dir, name), err)
		}
		for _, a := range record.Answers {
			for _, i := range questionIndex[a.Question] {
				result[i] = append(result[i], a.Data)
			}
		}
	}

	return result, nil
}

// DeleteData removes all stored answers of the questionnaire.
func (fs *fileSafe) DeleteData(questionnaireID string) error {
	if err := fileSafeValidID(questionnaireID); err != nil {
		return err
	}

	fs.mutex.Lock()
	defer fs.mutex.Unlock()

	if !fs.configured {
		return ErrFileSafeNotConfigured
	}

	delete(fs.counters, questionnaireID)

	dir := filepath.Join(fs.path, questionnaireID)
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("filesafe: can not delete %s: %w", dir, err)
	}
	fs.syncDir(fs.path)
	return nil
}

func (fs *fileSafe) FlushAndClose() {
}
