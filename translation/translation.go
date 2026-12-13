// SPDX-License-Identifier: Apache-2.0
// Copyright 2020,2021,2022 Marcus Soll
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

package translation

import (
	"embed"
	"encoding/json"
	"log"
	"reflect"
	"sort"
	"strings"
	"sync"
)

// Translation represents an object holding all translations
type Translation struct {
	Language                                            string
	CreatedBy                                           string
	Impressum                                           string
	PrivacyPolicy                                       string
	PreviousPage                                        string
	NextPage                                            string
	FinishQuestionnaire                                 string
	QuestionnaireProgress                               string
	Key                                                 string
	Password                                            string
	AccessResults                                       string
	JavaScriptRequired                                  string
	StartQuestionnaire                                  string
	ResponsiblePerson                                   string
	CanNotFindQuestionnaire                             string
	QuestionnaireClosed                                 string
	QuestionnaireDeleted                                string
	ErrorAnswer                                         string
	AnErrorOccured                                      string
	ErrorAnswersDifferentAmount                         string
	AppointmentYes                                      string
	AppointmentNo                                       string
	AppointmentOnlyIfNeeded                             string
	AppointmentCanNotSay                                string
	AppointmentName                                     string
	AppointmentRequired                                 string
	AppointmentOptional                                 string
	AppointmentComment                                  string
	AppointmentAll                                      string
	WeekdayMonday                                       string
	WeekdayTuesday                                      string
	WeekdayWednesday                                    string
	WeekdayThursday                                     string
	WeekdayFriday                                       string
	WeekdaySaturday                                     string
	WeekdaySunday                                       string
	ReloadSurveys                                       string
	SurveyReloadSuccessful                              string
	ReloadingDisabled                                   string
	RangeNoAnswer                                       string
	EditorAccess                                        string
	EditorActions                                       string
	EditorAddPage                                       string
	EditorAddQuestion                                   string
	EditorAllowBack                                     string
	EditorCanNotLoadTypes                               string
	EditorChangeType                                    string
	EditorChooseZipFirst                                string
	EditorCloseNow                                      string
	EditorCloseSurvey                                   string
	EditorClosed                                        string
	EditorCommitFailed                                  string
	EditorCommitSuccess                                 string
	EditorCommitSuccessLive                             string
	EditorCommitSuccessResults                          string
	EditorCommitSurvey                                  string
	EditorCommitted                                     string
	EditorContact                                       string
	EditorDelete                                        string
	EditorDeleteTypeKey                                 string
	EditorDeleteConfirmBtn                              string
	EditorDeleteCancel                                  string
	EditorDeleted                                       string
	EditorDismiss                                       string
	EditorDoNotRandomFirstN                             string
	EditorDoNotRandomLastN                              string
	EditorDownloadDraft                                 string
	EditorDownloadFailed                                string
	EditorDownloadZip                                   string
	EditorDraftDownloaded                               string
	EditorDraftHasErrors                                string
	EditorDraftLoaded                                   string
	EditorDuplicate                                     string
	EditorDuplicated                                    string
	EditorEndPage                                       string
	EditorErrorPrefix                                   string
	EditorExampleUser                                   string
	EditorFixErrorsBeforeCommit                         string
	EditorForbidden                                     string
	EditorFormat                                        string
	EditorID                                            string
	EditorIgnoreOwner                                   string
	EditorInvalidSlug                                   string
	EditorLanguage                                      string
	EditorListCommitted                                 string
	EditorLoadDraft                                     string
	EditorLoadFailed                                    string
	EditorLocalDrafts                                   string
	EditorMethod                                        string
	EditorMoveDown                                      string
	EditorMoveToPage                                    string
	EditorMoveUp                                        string
	EditorNewDraftCreated                               string
	EditorNewPasswordPrompt                             string
	EditorNewSurvey                                     string
	EditorNoCommitted                                   string
	EditorNoDraftOpen                                   string
	EditorNoDraftWithSlug                               string
	EditorNoDrafts                                      string
	EditorOpen                                          string
	EditorOpenDraft                                     string
	EditorOpenNow                                       string
	EditorPage                                          string
	EditorPages                                         string
	EditorPassword                                      string
	EditorPasswordUpdated                               string
	EditorRandomOrder                                   string
	EditorRandomPageOrder                               string
	EditorRemovePage                                    string
	EditorRemoveQuestion                                string
	EditorResultsPassword                               string
	EditorResultsPasswordBtn                            string
	EditorServerValidationFail                          string
	EditorShowProgress                                  string
	EditorSlugForNew                                    string
	EditorSlugForUploaded                               string
	EditorStartPage                                     string
	EditorStatusClosed                                  string
	EditorStatusOpen                                    string
	EditorSurveySettings                                string
	EditorSurveySlug                                    string
	EditorTableActions                                  string
	EditorTableStatus                                   string
	EditorTableSurvey                                   string
	EditorUpdated                                       string
	EditorUpload                                        string
	EditorUploadInvalid                                 string
	EditorUploadZip                                     string
	EditorUsername                                      string
	EditorValid                                         string
	EditorValidate                                      string
	EditorValidationErrors                              string
	EditorZipLoaded                                     string
	PhDateList                                          string
	PhPairList                                          string
	PhStringList                                        string
	PhTimeList                                          string
	PhTripleList                                        string
	QF_appointment_Days                                 string
	QF_appointment_DisallowVotesInPast                  string
	QF_appointment_ExceptDays                           string
	QF_appointment_FirstDate                            string
	QF_appointment_Format                               string
	QF_appointment_LastDate                             string
	QF_appointment_NameRequired                         string
	QF_appointment_Text                                 string
	QF_appointment_Time                                 string
	QF_bipolar_matrix_AnswerIDs                         string
	QF_bipolar_matrix_Format                            string
	QF_bipolar_matrix_Questions                         string
	QF_bipolar_matrix_Random                            string
	QF_bipolar_matrix_Required                          string
	QF_bipolar_matrix_Title                             string
	QF_date_Format                                      string
	QF_date_Question                                    string
	QF_date_Required                                    string
	QF_display_Format                                   string
	QF_display_Text                                     string
	QF_display_random_group_Format                      string
	QF_display_random_group_Text                        string
	QF_matrix_Answers                                   string
	QF_matrix_Format                                    string
	QF_matrix_Questions                                 string
	QF_matrix_Random                                    string
	QF_matrix_Required                                  string
	QF_matrix_Title                                     string
	QF_multiple_choice_Answers                          string
	QF_multiple_choice_Format                           string
	QF_multiple_choice_Question                         string
	QF_multiple_choice_Random                           string
	QF_number_Format                                    string
	QF_number_HasMinMax                                 string
	QF_number_HasStep                                   string
	QF_number_IgoreRecordIfLargerThan                   string
	QF_number_IgoreRecordIfLowerThan                    string
	QF_number_IgoreRecordLowerBound                     string
	QF_number_IgoreRecordUpperBound                     string
	QF_number_Max                                       string
	QF_number_Min                                       string
	QF_number_Question                                  string
	QF_number_Required                                  string
	QF_number_Step                                      string
	QF_range_Format                                     string
	QF_range_Max                                        string
	QF_range_Min                                        string
	QF_range_Question                                   string
	QF_range_ScaleEnd                                   string
	QF_range_ScaleStart                                 string
	QF_range_ShowScale                                  string
	QF_range_ShowValue                                  string
	QF_range_Start                                      string
	QF_range_Step                                       string
	QF_single_choice_Answers                            string
	QF_single_choice_Format                             string
	QF_single_choice_Question                           string
	QF_single_choice_Random                             string
	QF_single_choice_Required                           string
	QF_single_choice_optional_text_Answers              string
	QF_single_choice_optional_text_Format               string
	QF_single_choice_optional_text_Question             string
	QF_single_choice_optional_text_QuestionOptionalText string
	QF_single_choice_optional_text_Random               string
	QF_single_choice_optional_text_Required             string
	QF_single_choice_optional_text_RowsOptionalText     string
	QF_single_choice_optional_text_ShowOptionalText     string
	QF_text_Format                                      string
	QF_text_Lines                                       string
	QF_text_Question                                    string
	QF_text_Required                                    string
	QF_time_Format                                      string
	QF_time_Question                                    string
	QF_time_Required                                    string
	QH_appointment_ExceptDays                           string
	QH_appointment_Time                                 string
	QH_bipolar_matrix_AnswerIDs                         string
	QH_bipolar_matrix_Questions                         string
	QH_display_Text                                     string
	QH_display_random_group_Text                        string
	QH_matrix_Answers                                   string
	QH_matrix_Questions                                 string
	QH_multiple_choice_Answers                          string
	QH_range_Step                                       string
	QH_single_choice_Answers                            string
	QH_single_choice_optional_text_Answers              string
	QH_single_choice_optional_text_QuestionOptionalText string
	QH_single_choice_optional_text_ShowOptionalText     string
	QT_appointment                                      string
	QT_bipolar_matrix                                   string
	QT_date                                             string
	QT_display                                          string
	QT_display_random_group                             string
	QT_matrix                                           string
	QT_multiple_choice                                  string
	QT_number                                           string
	QT_range                                            string
	QT_single_choice                                    string
	QT_single_choice_optional_text                      string
	QT_text                                             string
	QT_time                                             string
	ValContactEmpty                                     string
	ValDuplicateAnswerID                                string
	ValEndEmpty                                         string
	ValIDDuplicate                                      string
	ValIDMatch                                          string
	ValIDUnderscore                                     string
	ValInvalidDate                                      string
	ValInvalidTime                                      string
	ValLastBeforeFirst                                  string
	ValMinMax                                           string
	ValMustBeDate                                       string
	ValMustBeInteger                                    string
	ValNoID                                             string
	ValNoPages                                          string
	ValPageNoQuestions                                  string
	ValPageQuestion                                     string
	ValPasswordEmpty                                    string
	ValPwMethodEmpty                                    string
	ValQuestion                                         string
	ValRequiredField                                    string
	ValSlugMatch                                        string
	ValStartEmpty                                       string
	ValStepMin                                          string
	ValTimeRequired                                     string
	ValUnknownType                                      string
	ValWeekdayRequired                                  string
}

const defaultLanguage = "en"

//go:embed *.json
var translationFiles embed.FS

var fixedDefaultTranslation Translation

var current string
var languageMap = make(map[string]Translation)
var rwlock sync.RWMutex

func init() {
	err := SetDefaultTranslation(defaultLanguage)
	if err != nil {
		log.Printf("Can not load default language (%s): %s", defaultLanguage, err.Error())
	}

	fixedDefaultTranslation = GetDefaultTranslation()
	if err != nil {
		panic(err)
	}
}

// GetTranslation returns a Translation struct of the given language.
func GetTranslation(language string) (Translation, error) {
	if language == "" {
		return GetDefaultTranslation(), nil
	}

	rwlock.RLock()
	t, ok := languageMap[language]
	rwlock.RUnlock()
	if ok {
		// We don't need to reload translation
		return t, nil
	}

	rwlock.Lock()
	defer rwlock.Unlock()

	file := strings.Join([]string{language, "json"}, ".")

	b, err := translationFiles.ReadFile(file)
	if err != nil {
		return Translation{}, err
	}
	t = Translation{}
	err = json.Unmarshal(b, &t)
	if err != nil {
		return Translation{}, err
	}

	// Set unknown strings to default value
	vp := reflect.ValueOf(&t)
	dv := reflect.ValueOf(fixedDefaultTranslation)
	v := vp.Elem()

	for i := 0; i < v.NumField(); i++ {
		if !v.Field(i).CanSet() {
			continue
		}
		if v.Field(i).Kind() != reflect.String {
			continue
		}
		if v.Field(i).String() == "" {
			v.Field(i).SetString(dv.Field(i).String())
		}
	}

	languageMap[language] = t
	return t, nil
}

// SetDefaultTranslation sets the default language to the provided one.
// Does nothing if it returns error != nil.
func SetDefaultTranslation(language string) error {
	if language == "" {
		return nil
	}

	// Just load it in cache and ensure no error occures
	_, err := GetTranslation(language)
	// Since those are locked in GetTranslation, we need to load the language first before locking mutex
	rwlock.Lock()
	defer rwlock.Unlock()
	if err != nil {
		return err
	}
	current = language
	return nil
}

// GetDefaultTranslation returns a Translation struct of the current default language.
func GetDefaultTranslation() Translation {
	rwlock.RLock()
	defer rwlock.RUnlock()
	return languageMap[current]
}

// GetLanguages returns the names of all available languages (embedded translation files), sorted.
func GetLanguages() []string {
	entries, err := translationFiles.ReadDir(".")
	if err != nil {
		return []string{}
	}
	languages := make([]string, 0, len(entries))
	for i := range entries {
		name := strings.TrimSuffix(entries[i].Name(), ".json")
		if name != entries[i].Name() {
			languages = append(languages, name)
		}
	}
	sort.Strings(languages)
	return languages
}
